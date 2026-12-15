package pipeline

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/timofey/newsroom/internal/config"
	"github.com/timofey/newsroom/internal/editorial"
	"github.com/timofey/newsroom/internal/llm"
	"github.com/timofey/newsroom/internal/queue"
	"github.com/timofey/newsroom/internal/testdb"
)

// eventLLM embeds by keyword and answers the repeat prompt by keyword.
type eventLLM struct {
	mu     sync.Mutex
	repeat int
	embeds int
}

func (f *eventLLM) Embed(_ context.Context, text string) ([]float32, error) {
	f.mu.Lock()
	f.embeds++
	f.mu.Unlock()
	v := make([]float32, 1536)
	switch {
	case strings.Contains(text, "Fes Retail"):
		v[0] = 1
	case strings.Contains(text, "зарплат"):
		v[0], v[1] = 1, 0.9 // cosine 0.74 with the Fes Retail story: gray zone
	case strings.Contains(text, "Valve"):
		v[5] = 1
	default:
		v[9] = 1
	}
	return v, nil
}

func (f *eventLLM) ChatJSON(_ context.Context, req llm.ChatRequest) (llm.ChatResult, error) {
	if req.System != editorial.RepeatSystemPrompt {
		return llm.ChatResult{}, nil
	}
	f.mu.Lock()
	f.repeat++
	f.mu.Unlock()
	user := req.Messages[0].Text
	same := strings.Contains(user, "Fes Retail") && strings.Contains(user, "зарплат")
	b, _ := json.Marshal(map[string]any{"same_event": same, "new_fact": "", "reason": "test"})
	return llm.ChatResult{Content: string(b)}, nil
}

func (f *eventLLM) GenerateImage(context.Context, string) ([]byte, error) { return nil, nil }
func (f *eventLLM) Configured(string) bool                                { return true }
func (f *eventLLM) EmbeddingsConfigured() bool                            { return true }
func (f *eventLLM) ImagesConfigured() bool                                { return false }

func TestRepeatCheckDB(t *testing.T) {
	pool := testdb.Open(t)
	ctx := context.Background()
	for _, c := range []string{"ednews", "edtech", "edai"} {
		if _, err := pool.Exec(ctx, `INSERT INTO channels (id, chat, title) VALUES ($1, '@'||$1, $1)`, c); err != nil {
			t.Fatal(err)
		}
	}
	story := func(headline string) int64 {
		sa := StoryAnalysis{Analysis: editorial.Analysis{Headline: headline, Summary: headline, Importance: 0.6, Urgency: "normal"}}
		raw, _ := json.Marshal(sa)
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO stories (title, status, analysis) VALUES ($1,'routed',$2) RETURNING id`, headline, raw).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	post := func(storyID int64, channel, status string) {
		if _, err := pool.Exec(ctx, `INSERT INTO posts (story_id, channel_id, text, status, not_before, expires_at, published_at)
			VALUES ($1,$2,'текст',$3, now(), now()+interval '6 hours', CASE WHEN $3='published' THEN now() END)`, storyID, channel, status); err != nil {
			t.Fatal(err)
		}
	}
	first := story("Сотрудники Fes Retail жалуются на задержки выплат")
	post(first, "ednews", "published")
	valve := story("Valve засудят за монополию Steam")
	post(valve, "edtech", "scheduled")
	again := story("Работники магазинов RE и СИН пожаловались на задержки зарплат")
	other := story("Новая модель телескопа")

	f := &eventLLM{}
	p := &Pipeline{Pool: pool, LLM: f, Cfg: &config.Config{
		RepeatCheck: true, RepeatWindow: 48 * time.Hour, RepeatHigh: 0.85, RepeatLow: 0.55,
		MaxChannelsPerStory: 2, EmbeddingDims: 1536,
	}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	sa := func(id int64) editorial.Analysis {
		a, err := p.loadAnalysis(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return a.Analysis
	}

	d, err := p.CheckRepeat(ctx, pool, again, "ednews", sa(again), "test")
	if err != nil {
		t.Fatal(err)
	}
	if d.Verdict != VerdictRepeat || d.SamePost == nil || d.Best.StoryID != first {
		t.Fatalf("same channel: %+v", d)
	}
	d, err = p.CheckRepeat(ctx, pool, again, "edai", sa(again), "test")
	if err != nil {
		t.Fatal(err)
	}
	if d.Verdict != VerdictRepeat || len(d.Others) != 1 {
		t.Fatalf("other channel must be dropped: %+v", d)
	}
	if f.repeat != 1 {
		t.Fatalf("gray-zone verdict must be cached, model asked %d times", f.repeat)
	}
	var dup *int64
	if err := pool.QueryRow(ctx, `SELECT duplicate_of FROM stories WHERE id=$1`, again).Scan(&dup); err != nil || dup == nil || *dup != first {
		t.Fatalf("story must be linked to the handled event: %v %v", dup, err)
	}
	d, err = p.CheckRepeat(ctx, pool, other, "edtech", sa(other), "test")
	if err != nil {
		t.Fatal(err)
	}
	if d.Verdict != VerdictNew {
		t.Fatalf("different event: %+v", d)
	}

	// WritePost drops the repeat before calling the writer and records why.
	payload, _ := json.Marshal(writePayload{StoryID: again, ChannelID: "ednews"})
	p.Profiles = []editorial.Profile{{ID: "ednews", Chat: "@ednews", MaxChars: 600}}
	if err := p.WritePost(ctx, queue.Job{Payload: payload}); err != nil {
		t.Fatal(err)
	}
	var posts, drops int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM posts WHERE story_id=$1`, again).Scan(&posts)
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM repeat_checks WHERE story_id=$1 AND verdict='repeat' AND reason<>''`, again).Scan(&drops)
	if posts != 0 || drops != 1 {
		t.Fatalf("repeat must be dropped and recorded: posts=%d drops=%d", posts, drops)
	}
}
