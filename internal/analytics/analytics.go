// Package analytics stores post and channel statistics reported by the
// Telegram collector (the user account is a channel admin, so it sees views,
// forwards, reactions and subscriber counts) and produces weekly conclusions
// and promotion recommendations for the operating agent «Редакция».
// Nothing is sent to the owner: insights are read through GET /api/insights.
package analytics

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/timofey/newsroom/internal/editorial"
	"github.com/timofey/newsroom/internal/llm"
	"github.com/timofey/newsroom/internal/policy"
	"github.com/timofey/newsroom/internal/queue"
)

// KindWeekly is the weekly insights job.
const KindWeekly = "insights.weekly"

// PostRef tells the collector which messages to read stats for.
type PostRef struct {
	PostID     int64   `json:"post_id"`
	Chat       string  `json:"chat"`
	MessageIDs []int64 `json:"message_ids"`
}

// PostStat is one stats snapshot of a post.
type PostStat struct {
	PostID    int64          `json:"post_id"`
	Views     int            `json:"views"`
	Forwards  int            `json:"forwards"`
	Reactions map[string]int `json:"reactions"`
}

// ChannelStat is one snapshot of a target channel.
type ChannelStat struct {
	Chat        string          `json:"chat"`
	Subscribers int             `json:"subscribers"`
	Raw         json.RawMessage `json:"raw,omitempty"`
}

// ChatLLM is the subset of the model client used here.
type ChatLLM interface {
	ChatJSON(ctx context.Context, req llm.ChatRequest) (llm.ChatResult, error)
}

// Service implements stats storage and weekly insights.
type Service struct {
	Pool     *pgxpool.Pool
	LLM      ChatLLM
	Profiles []editorial.Profile
	Log      *slog.Logger
}

// RecentPosts lists published posts of the last days.
func (s *Service) RecentPosts(ctx context.Context, days int) ([]PostRef, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT p.id, c.chat, p.telegram_message_ids FROM posts p JOIN channels c ON c.id=p.channel_id
		WHERE p.status='published' AND p.published_at > now() - make_interval(days => $1)
		ORDER BY p.published_at DESC LIMIT 1000`, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PostRef{}
	for rows.Next() {
		var r PostRef
		if err := rows.Scan(&r.PostID, &r.Chat, &r.MessageIDs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SavePostStats stores snapshots.
func (s *Service) SavePostStats(ctx context.Context, stats []PostStat) error {
	for _, st := range stats {
		total := 0
		for _, n := range st.Reactions {
			total += n
		}
		raw, _ := json.Marshal(st.Reactions)
		if _, err := s.Pool.Exec(ctx, `INSERT INTO post_stats (post_id, views, forwards, reactions_total, reactions) VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`,
			st.PostID, st.Views, st.Forwards, total, raw); err != nil {
			return err
		}
	}
	return nil
}

// SaveChannelStats stores channel snapshots (matched by chat username).
func (s *Service) SaveChannelStats(ctx context.Context, stats []ChannelStat) error {
	for _, st := range stats {
		raw := st.Raw
		if len(raw) == 0 {
			raw = json.RawMessage(`{}`)
		}
		if _, err := s.Pool.Exec(ctx, `INSERT INTO channel_stats (channel_id, subscribers, raw) SELECT id, $2, $3 FROM channels WHERE lower(chat)=lower($1) ON CONFLICT DO NOTHING`,
			st.Chat, st.Subscribers, raw); err != nil {
			return err
		}
	}
	return nil
}

// WeekStart returns Monday 00:00 of t's week in loc.
func WeekStart(t time.Time, loc *time.Location) time.Time {
	lt := t.In(loc)
	offset := (int(lt.Weekday()) + 6) % 7
	d := time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, loc)
	return d.AddDate(0, 0, -offset)
}

// MaybeEnqueueWeekly enqueues the weekly job once per week on Monday after
// 09:00 local time. Safe to call often.
func (s *Service) MaybeEnqueueWeekly(ctx context.Context, now time.Time, loc *time.Location) error {
	lt := now.In(loc)
	if lt.Weekday() != time.Monday || lt.Hour() < 9 {
		return nil
	}
	week := WeekStart(now, loc).Format("2006-01-02")
	_, err := queue.Enqueue(ctx, s.Pool, KindWeekly, map[string]string{"week_start": week}, queue.Options{DedupKey: "insights:" + week, MaxAttempts: 3})
	return err
}

type postRow struct {
	ChannelID string
	Text      string
	Views     int
	Reactions int
	Forwards  int
	Hour      int
	HasMedia  bool
	Length    int
}

// jsonbMediaCount is how many media items a post has. posts.media is sometimes
// a JSON scalar (a nil Go slice is stored as null), and jsonb_array_length
// then fails with SQLSTATE 22023 "cannot get array length of a scalar".
const jsonbMediaCount = `(CASE WHEN jsonb_typeof(p.media) = 'array' THEN jsonb_array_length(p.media) ELSE 0 END)`

// Weekly builds the stats digest for the previous 7 days and asks the model
// for conclusions. Results are stored in insights and style hints in kv.
func (s *Service) Weekly(ctx context.Context, job queue.Job) error {
	var in struct {
		WeekStart string `json:"week_start"`
	}
	if err := json.Unmarshal(job.Payload, &in); err != nil {
		return &queue.Permanent{Err: err}
	}
	byChannel, err := s.loadWeekPosts(ctx)
	if err != nil {
		return err
	}
	digest := s.digest(ctx, byChannel)
	if strings.TrimSpace(digest) == "" {
		return nil
	}
	res, err := s.LLM.ChatJSON(ctx, llm.ChatRequest{
		Purpose:   llm.PurposeInsights,
		System:    editorial.InsightsSystemPrompt,
		Messages:  []llm.Message{{Role: "user", Text: digest}},
		MaxTokens: 2500,
	})
	if err != nil {
		return err
	}
	var out struct {
		Channels map[string]struct {
			Conclusions     []string `json:"conclusions"`
			Recommendations []string `json:"recommendations"`
			StyleHints      []string `json:"style_hints"`
		} `json:"channels"`
		Ideas []string `json:"ideas"`
	}
	if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
		return err
	}
	content, _ := json.Marshal(map[string]any{"digest": digest, "insights": out, "model": res.Route.Provider + ":" + res.Route.Model})
	if _, err := s.Pool.Exec(ctx, `INSERT INTO insights (week_start, content) VALUES ($1,$2) ON CONFLICT (week_start) DO UPDATE SET content=$2, created_at=now()`, in.WeekStart, content); err != nil {
		return err
	}
	for id, ch := range out.Channels {
		if len(ch.StyleHints) == 0 {
			continue
		}
		hints := ch.StyleHints
		if len(hints) > 4 {
			hints = hints[:4]
		}
		raw, _ := json.Marshal(hints)
		if _, err := s.Pool.Exec(ctx, `INSERT INTO kv (key, value) VALUES ($1,$2) ON CONFLICT (key) DO UPDATE SET value=$2, updated_at=now()`, "style_hints:"+id, raw); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) loadWeekPosts(ctx context.Context) (map[string][]postRow, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT p.channel_id, p.text, COALESCE(st.views,0), COALESCE(st.reactions_total,0), COALESCE(st.forwards,0),
		       EXTRACT(HOUR FROM p.published_at AT TIME ZONE 'Europe/Moscow')::int, `+jsonbMediaCount+` > 0
		FROM posts p
		LEFT JOIN LATERAL (SELECT views, reactions_total, forwards FROM post_stats WHERE post_id=p.id ORDER BY captured_at DESC LIMIT 1) st ON true
		WHERE p.status='published' AND p.published_at > now() - interval '7 days'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byChannel := map[string][]postRow{}
	for rows.Next() {
		var r postRow
		if err := rows.Scan(&r.ChannelID, &r.Text, &r.Views, &r.Reactions, &r.Forwards, &r.Hour, &r.HasMedia); err != nil {
			return nil, err
		}
		r.Length = len([]rune(policy.PlainText(r.Text)))
		byChannel[r.ChannelID] = append(byChannel[r.ChannelID], r)
	}
	return byChannel, rows.Err()
}

func (s *Service) digest(ctx context.Context, byChannel map[string][]postRow) string {
	var b strings.Builder
	for _, prof := range s.Profiles {
		posts := byChannel[prof.ID]
		var subsNow, subsWeekAgo int
		_ = s.Pool.QueryRow(ctx, `SELECT COALESCE((SELECT subscribers FROM channel_stats WHERE channel_id=$1 ORDER BY captured_at DESC LIMIT 1),0),
			COALESCE((SELECT subscribers FROM channel_stats WHERE channel_id=$1 AND captured_at < now()-interval '7 days' ORDER BY captured_at DESC LIMIT 1),0)`, prof.ID).Scan(&subsNow, &subsWeekAgo)
		fmt.Fprintf(&b, "Канал %s (%s): постов за неделю %d, подписчиков %d (неделю назад %d)\n", prof.ID, prof.Title, len(posts), subsNow, subsWeekAgo)
		if len(posts) == 0 {
			b.WriteString("\n")
			continue
		}
		sort.Slice(posts, func(i, j int) bool { return posts[i].Views > posts[j].Views })
		total, media, mediaViews := 0, 0, 0
		hours := map[int][]int{}
		for _, p := range posts {
			total += p.Views
			if p.HasMedia {
				media++
				mediaViews += p.Views
			}
			hours[p.Hour] = append(hours[p.Hour], p.Views)
		}
		fmt.Fprintf(&b, "Средние просмотры %d. С медиа %d постов", total/len(posts), media)
		if media > 0 {
			fmt.Fprintf(&b, " (в среднем %d)", mediaViews/media)
		}
		b.WriteString(".\nПросмотры по часам МСК: ")
		hs := make([]int, 0, len(hours))
		for h := range hours {
			hs = append(hs, h)
		}
		sort.Ints(hs)
		for _, h := range hs {
			sum := 0
			for _, v := range hours[h] {
				sum += v
			}
			fmt.Fprintf(&b, "%d:00 %d; ", h, sum/len(hours[h]))
		}
		b.WriteString("\nЛучшие посты:\n")
		for i := 0; i < len(posts) && i < 5; i++ {
			writePost(&b, posts[i])
		}
		b.WriteString("Худшие посты:\n")
		for i := len(posts) - 1; i >= 0 && i >= len(posts)-3 && i >= 5; i-- {
			writePost(&b, posts[i])
		}
		b.WriteString("\n")
	}
	return b.String()
}

func writePost(b *strings.Builder, p postRow) {
	text := strings.Join(strings.Fields(policy.PlainText(p.Text)), " ")
	if r := []rune(text); len(r) > 140 {
		text = string(r[:140])
	}
	fmt.Fprintf(b, "- %d просмотров, %d реакций, %d репостов, %d символов, медиа: %v, %d:00. %s\n", p.Views, p.Reactions, p.Forwards, p.Length, p.HasMedia, p.Hour, text)
}
