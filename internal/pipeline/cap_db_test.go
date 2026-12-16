package pipeline

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/timofey/newsroom/internal/config"
	"github.com/timofey/newsroom/internal/editorial"
	"github.com/timofey/newsroom/internal/llm"
	"github.com/timofey/newsroom/internal/queue"
	"github.com/timofey/newsroom/internal/testdb"
)

// scriptLLM records every model call. Classify returns a fixed analysis.
type scriptLLM struct {
	classify editorial.Analysis
	chats    int
	writes   int
}

func (f *scriptLLM) ChatJSON(_ context.Context, req llm.ChatRequest) (llm.ChatResult, error) {
	f.chats++
	if req.Purpose == llm.PurposeWrite {
		f.writes++
		b, _ := json.Marshal(map[string]string{"text": "Короткий факт для канала."})
		return llm.ChatResult{Content: string(b)}, nil
	}
	b, _ := json.Marshal(f.classify)
	return llm.ChatResult{Content: string(b)}, nil
}

func (f *scriptLLM) Embed(context.Context, string) ([]float32, error) {
	return nil, llm.ErrNotConfigured
}
func (f *scriptLLM) GenerateImage(context.Context, string) ([]byte, error) {
	return nil, llm.ErrNotConfigured
}
func (f *scriptLLM) Configured(string) bool     { return true }
func (f *scriptLLM) EmbeddingsConfigured() bool { return false }
func (f *scriptLLM) ImagesConfigured() bool     { return false }

func moscowAfternoon(t *testing.T) time.Time {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Moscow")
	require.NoError(t, err)
	return time.Date(2026, 12, 16, 15, 0, 0, 0, loc)
}

func newsProfile(cap int) editorial.Profile {
	return editorial.Profile{
		ID: "ednews", Chat: "@ediagNews", Title: "eDNews", Signature: "eDNews",
		Timezone: "Europe/Moscow", Window: editorial.Window{Start: "08:00", End: "22:00"},
		MaxPostsPerDay: cap, MinIntervalMinutes: 30, MinImportance: 0.35, MinFit: 0.6,
		UrgentMinImportance: 0.8, MaxChars: 600, TTLHours: 6,
	}
}

func capPipeline(pool *pgxpool.Pool, f *scriptLLM, prof editorial.Profile, now time.Time) *Pipeline {
	return &Pipeline{
		Pool: pool, LLM: f, Profiles: []editorial.Profile{prof},
		Cfg: &config.Config{RepeatCheck: false, MaxChannelsPerStory: 1},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return now },
	}
}

func insertPlainChannel(ctx context.Context, pool *pgxpool.Pool, id, chat string) error {
	_, err := pool.Exec(ctx, `INSERT INTO channels (id, chat, title) VALUES ($1,$2,$1)`, id, chat)
	return err
}

func fillPublished(t *testing.T, ctx context.Context, pool *pgxpool.Pool, channel string, n int, at time.Time) {
	t.Helper()
	for i := 0; i < n; i++ {
		var sid int64
		require.NoError(t, pool.QueryRow(ctx, `INSERT INTO stories (title, status) VALUES ($1,'routed') RETURNING id`, channel).Scan(&sid))
		_, err := pool.Exec(ctx, `INSERT INTO posts (story_id, channel_id, text, status, not_before, expires_at, published_at)
			VALUES ($1,$2,'уже вышло','published',$3,$4,$3)`, sid, channel, at, at.Add(6*time.Hour))
		require.NoError(t, err)
	}
}

func insertAnalyzedStory(t *testing.T, ctx context.Context, pool *pgxpool.Pool, sa StoryAnalysis) int64 {
	t.Helper()
	raw, err := json.Marshal(sa)
	require.NoError(t, err)
	var id int64
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO stories (title, status, analysis) VALUES ('сюжет','routed',$1) RETURNING id`, raw).Scan(&id))
	return id
}

func insertCollectingStory(t *testing.T, ctx context.Context, pool *pgxpool.Pool, posted time.Time) int64 {
	t.Helper()
	var sourceID, storyID int64
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO sources (kind, external_id, title) VALUES ('telegram','src','Источник') RETURNING id`).Scan(&sourceID))
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO stories (title, status) VALUES ('сюжет','collecting') RETURNING id`).Scan(&storyID))
	_, err := pool.Exec(ctx, `INSERT INTO signals (source_id, external_message_id, text, content_hash, posted_at, story_id)
		VALUES ($1,'m1','текст новости','hash1',$2,$3)`, sourceID, posted, storyID)
	require.NoError(t, err)
	return storyID
}

func TestWriteSkipsCappedChannel(t *testing.T) {
	pool := testdb.Open(t)
	ctx := context.Background()
	now := moscowAfternoon(t)
	require.NoError(t, insertPlainChannel(ctx, pool, "ednews", "@ediagNews"))
	fillPublished(t, ctx, pool, "ednews", 2, now.Add(-2*time.Hour))

	storyID := insertAnalyzedStory(t, ctx, pool, StoryAnalysis{
		Analysis: editorial.Analysis{Headline: "Обычная новость", Importance: 0.5, Summary: "суть"},
	})
	f := &scriptLLM{}
	p := capPipeline(pool, f, newsProfile(2), now)
	payload, _ := json.Marshal(writePayload{StoryID: storyID, ChannelID: "ednews", Angle: "коротко"})
	require.NoError(t, p.WritePost(ctx, queue.Job{Payload: payload}))

	assert.Zero(t, f.chats, "writer must not be called once the daily cap is spent")
	assert.Zero(t, f.writes)
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM posts WHERE story_id=$1`, storyID).Scan(&n))
	assert.Zero(t, n)
}

func TestWriteUrgentDespiteCap(t *testing.T) {
	pool := testdb.Open(t)
	ctx := context.Background()
	now := moscowAfternoon(t)
	require.NoError(t, insertPlainChannel(ctx, pool, "ednews", "@ediagNews"))
	fillPublished(t, ctx, pool, "ednews", 2, now.Add(-2*time.Hour))

	storyID := insertAnalyzedStory(t, ctx, pool, StoryAnalysis{
		Analysis: editorial.Analysis{Headline: "Срочная новость", Importance: 0.95, Urgency: editorial.UrgencyBreaking, Summary: "суть"},
		Urgent:   true,
	})
	f := &scriptLLM{}
	p := capPipeline(pool, f, newsProfile(2), now)
	payload, _ := json.Marshal(writePayload{StoryID: storyID, ChannelID: "ednews", Angle: "срочно"})
	require.NoError(t, p.WritePost(ctx, queue.Job{Payload: payload}))

	assert.Equal(t, 1, f.writes)
	var n int
	var urgent bool
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*), bool_or(urgent) FROM posts WHERE story_id=$1`, storyID).Scan(&n, &urgent))
	assert.Equal(t, 1, n)
	assert.True(t, urgent, "a breaking post above the urgent threshold still bypasses the cap")
}

func TestAnalyzeDropsOnlyChannelAtCap(t *testing.T) {
	pool := testdb.Open(t)
	ctx := context.Background()
	now := moscowAfternoon(t)
	require.NoError(t, insertPlainChannel(ctx, pool, "ednews", "@ediagNews"))
	fillPublished(t, ctx, pool, "ednews", 2, now.Add(-2*time.Hour))
	storyID := insertCollectingStory(t, ctx, pool, now)

	f := &scriptLLM{classify: normalNews()}
	p := capPipeline(pool, f, newsProfile(2), now)
	payload, _ := json.Marshal(storyPayload{StoryID: storyID})
	require.NoError(t, p.AnalyzeStory(ctx, queue.Job{Payload: payload}))

	assert.Zero(t, f.writes)
	assert.Equal(t, 1, f.chats, "classification already ran; the writer must not")
	var status, reason string
	require.NoError(t, pool.QueryRow(ctx, `SELECT status, reject_reason FROM stories WHERE id=$1`, storyID).Scan(&status, &reason))
	assert.Equal(t, "rejected", status)
	assert.Equal(t, "daily cap", reason)
	var jobs int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM jobs`).Scan(&jobs))
	assert.Zero(t, jobs, "no media or post.write job, so no further model calls")
}

func TestAnalyzeKeepsUrgentWhenCapped(t *testing.T) {
	pool := testdb.Open(t)
	ctx := context.Background()
	now := moscowAfternoon(t)
	require.NoError(t, insertPlainChannel(ctx, pool, "ednews", "@ediagNews"))
	fillPublished(t, ctx, pool, "ednews", 2, now.Add(-2*time.Hour))
	storyID := insertCollectingStory(t, ctx, pool, now)

	a := normalNews()
	a.Urgency = editorial.UrgencyBreaking
	a.Importance = 0.95
	f := &scriptLLM{classify: a}
	p := capPipeline(pool, f, newsProfile(2), now)
	payload, _ := json.Marshal(storyPayload{StoryID: storyID})
	require.NoError(t, p.AnalyzeStory(ctx, queue.Job{Payload: payload}))

	var status, reason string
	require.NoError(t, pool.QueryRow(ctx, `SELECT status, reject_reason FROM stories WHERE id=$1`, storyID).Scan(&status, &reason))
	assert.Equal(t, "routed", status)
	assert.Empty(t, reason)
	var mediaJobs int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind=$1`, KindStoryMedia).Scan(&mediaJobs))
	assert.Equal(t, 1, mediaJobs)
}

func normalNews() editorial.Analysis {
	return editorial.Analysis{
		IsNews: true, Headline: "Заголовок", Importance: 0.6, Urgency: editorial.UrgencyNormal,
		Topic: editorial.TopicNews, TopicConfidence: 0.9, Facts: []string{"факт"},
		Channels: map[string]editorial.ChannelFit{"ednews": {Fit: 0.9, Angle: "коротко"}},
	}
}
