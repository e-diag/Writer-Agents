package threads

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/timofey/newsroom/internal/llm"
	"github.com/timofey/newsroom/internal/queue"
	"github.com/timofey/newsroom/internal/testdb"
)

type scriptLLM struct {
	text  string
	err   error
	calls int
}

func (s *scriptLLM) ChatJSON(_ context.Context, req llm.ChatRequest) (llm.ChatResult, error) {
	s.calls++
	if req.Purpose != llm.PurposeThreads {
		return llm.ChatResult{}, llm.ErrNotConfigured
	}
	if s.err != nil {
		return llm.ChatResult{}, s.err
	}
	raw, _ := json.Marshal(map[string]string{"text": s.text})
	return llm.ChatResult{Content: string(raw)}, nil
}

type memAlerts struct {
	mu   sync.Mutex
	keys []string
	msgs []string
}

func (m *memAlerts) Raise(_ context.Context, key, _, msg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.keys = append(m.keys, key)
	m.msgs = append(m.msgs, msg)
}

func (m *memAlerts) joined() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := ""
	for _, msg := range m.msgs {
		out += msg
	}
	return out
}

func seedPost(t *testing.T, pool *pgxpool.Pool, channel string, published time.Time, importance float64, views, reactions, forwards int, media string, msg int64) int64 {
	t.Helper()
	ctx := context.Background()
	_, err := pool.Exec(ctx, `INSERT INTO channels (id, chat, title) VALUES ($1,$1,$1) ON CONFLICT DO NOTHING`, channel)
	require.NoError(t, err)
	var storyID int64
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO stories (title) VALUES ('story') RETURNING id`).Scan(&storyID))
	if media == "" {
		media = "[]"
	}
	var postID int64
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO posts (story_id, channel_id, text, media, status, importance, not_before, expires_at, published_at, telegram_message_ids)
		VALUES ($1,$2,$3,$4::jsonb,'published',$5,$6,$6,$6,$7) RETURNING id`,
		storyID, channel, "<b>Цена</b> — выросла… до 10%.", media, importance, published, []int64{msg}).Scan(&postID))
	if views+reactions+forwards > 0 {
		_, err = pool.Exec(ctx, `INSERT INTO post_stats (post_id, views, forwards, reactions_total) VALUES ($1,$2,$3,$4)`, postID, views, forwards, reactions)
		require.NoError(t, err)
	}
	return postID
}

func setPostText(t *testing.T, pool *pgxpool.Pool, id int64, text string) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `UPDATE posts SET text=$2 WHERE id=$1`, id, text)
	require.NoError(t, err)
}

func TestCandidatesPreferThreadsFitAndSkipTragedies(t *testing.T) {
	pool := testdb.Open(t)
	now := msk(2026, 12, 16, 12, 0)
	wallet := seedPost(t, pool, "ednews", now.Add(-2*time.Hour), 0.3, 10, 0, 0, "", 11)
	flop := seedPost(t, pool, "ednews", now.Add(-time.Hour), 0.95, 9000, 0, 0, "", 12)
	tragedy := seedPost(t, pool, "ednews", now.Add(-time.Hour), 0.99, 50, 0, 0, "", 14)
	_ = seedPost(t, pool, "edtech", now.Add(-time.Hour), 0.99, 100000, 0, 0, "", 13)
	setPostText(t, pool, wallet, "Цены на авто выросли, рубль просел.")
	setPostText(t, pool, flop, "MrBeast устроил раздачу денег подписчикам.")
	setPostText(t, pool, tragedy, "Умерла Татьяна Тарасова.")
	svc := &Service{Pool: pool, Clock: testClock(), Now: func() time.Time { return now }}
	got, err := svc.candidates(context.Background(), now)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, wallet, got[0].PostID, "wallet topic beats a high-view giveaway")
	assert.Equal(t, flop, got[1].PostID)
	assert.Equal(t, "https://t.me/ediagNews/11", got[0].Link)
}

func TestPlanSkipsSlotWhenOnlyTragediesRemain(t *testing.T) {
	pool := testdb.Open(t)
	now := msk(2026, 12, 16, 12, 0)
	id := seedPost(t, pool, "ednews", now.Add(-time.Hour), 0.9, 20, 0, 0, "", 31)
	setPostText(t, pool, id, "Умерла Татьяна Тарасова.")
	alerts := &memAlerts{}
	svc := &Service{
		Pool: pool, Alerts: alerts, Log: slog.New(slog.DiscardHandler),
		Enabled: true, Clock: testClock(), Now: func() time.Time { return now },
		EnvToken: "t", UserID: "u",
	}
	err := svc.Plan(context.Background(), queue.Job{})
	var retry *queue.RetryAt
	require.ErrorAs(t, err, &retry)
	assert.Contains(t, retry.Reason, "no ednews posts")
	assert.Empty(t, alerts.keys)
	var n int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM jobs WHERE kind=$1`, KindPublish).Scan(&n))
	assert.Equal(t, 0, n)
}

func TestPublishSkipsTragedyAndLLMSKIPWithoutAlert(t *testing.T) {
	pool := testdb.Open(t)
	now := msk(2026, 12, 16, 12, 0)
	alerts := &memAlerts{}
	svc := &Service{
		Pool: pool, LLM: &scriptLLM{text: "SKIP"}, Alerts: alerts,
		Log: slog.New(slog.DiscardHandler), Enabled: true, Clock: testClock(),
		Now: func() time.Time { return now }, EnvToken: "t", UserID: "u",
		Client: &Client{BaseURL: "http://127.0.0.1"},
	}
	ctx := context.Background()

	tragedy := seedPost(t, pool, "ednews", now.Add(-time.Hour), 0.8, 2, 0, 0, "", 41)
	setPostText(t, pool, tragedy, "Умерла Татьяна Тарасова.")
	require.NoError(t, svc.Publish(ctx, queue.Job{Payload: []byte(`{"post_id":` + itoa(tragedy) + `}`), Attempts: 1, MaxAttempts: 5}))
	var status, reason string
	require.NoError(t, pool.QueryRow(ctx, `SELECT status, error FROM threads_posts WHERE post_id=$1`, tragedy).Scan(&status, &reason))
	assert.Equal(t, "skipped", status)
	assert.Equal(t, "tragedy", reason)

	clean := seedPost(t, pool, "ednews", now.Add(-30*time.Minute), 0.6, 10, 0, 0, "", 42)
	setPostText(t, pool, clean, "Путин заявил о безработице в России.")
	require.NoError(t, svc.Publish(ctx, queue.Job{Payload: []byte(`{"post_id":` + itoa(clean) + `}`), Attempts: 1, MaxAttempts: 5}))
	require.NoError(t, pool.QueryRow(ctx, `SELECT status, error FROM threads_posts WHERE post_id=$1`, clean).Scan(&status, &reason))
	assert.Equal(t, "skipped", status)
	assert.Equal(t, "llm skip", reason)
	assert.Empty(t, alerts.keys)

	short := seedPost(t, pool, "ednews", now.Add(-20*time.Minute), 0.6, 10, 0, 0, "", 43)
	setPostText(t, pool, short, "Короткий факт про цены.")
	svc.LLM = &scriptLLM{text: "В городе погибли люди после взрыва."}
	require.NoError(t, svc.Publish(ctx, queue.Job{Payload: []byte(`{"post_id":` + itoa(short) + `}`), Attempts: 1, MaxAttempts: 5}))
	require.NoError(t, pool.QueryRow(ctx, `SELECT status, error FROM threads_posts WHERE post_id=$1`, short).Scan(&status, &reason))
	assert.Equal(t, "skipped", status)
	assert.Equal(t, "tragedy", reason)
	assert.Empty(t, alerts.keys)
}

func TestPublishRecordsThreadAndSkipsASecondTime(t *testing.T) {
	pool := testdb.Open(t)
	const token = "super-secret-token"
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path)
		if r.Method == http.MethodPost && r.URL.Path != "" {
			_ = r.ParseForm()
			assert.Equal(t, token, r.Form.Get("access_token"))
			assert.NotContains(t, r.Form.Get("text"), "—")
			assert.NotContains(t, r.Form.Get("text"), "…")
		}
		switch r.URL.Path {
		case "/v1.0/user-1/threads":
			assert.Equal(t, "IMAGE", r.Form.Get("media_type"))
			assert.Equal(t, "https://cdn.example/a.jpg", r.Form.Get("image_url"))
			assert.NotContains(t, r.Form.Get("text"), "t.me/ediagNews")
			_, _ = io.WriteString(w, `{"id":"cont-1"}`)
		case "/v1.0/user-1/threads_publish":
			assert.Equal(t, "cont-1", r.Form.Get("creation_id"))
			_, _ = io.WriteString(w, `{"id":"media-9"}`)
		default:
			_, _ = io.WriteString(w, `{"permalink":"https://www.threads.net/@ediag/post/9"}`)
		}
	}))
	t.Cleanup(srv.Close)

	now := msk(2026, 12, 16, 12, 0)
	media := `[{"kind":"photo","path":"/data/media/a.jpg","url":"https://cdn.example/a.jpg"}]`
	postID := seedPost(t, pool, "ednews", now.Add(-time.Hour), 0.7, 10, 0, 0, media, 21)
	model := &scriptLLM{text: "Ставка — выросла…\nЭто максимум.\nТретья строка\nЧетвёртая"}
	alerts := &memAlerts{}
	svc := &Service{
		Pool: pool, LLM: model, Alerts: alerts, Log: slog.New(slog.DiscardHandler),
		Client: &Client{BaseURL: srv.URL, HTTP: srv.Client()}, UserID: "user-1", EnvToken: token,
		Enabled: true, Clock: testClock(), Now: func() time.Time { return now },
	}
	ctx := context.Background()
	require.NoError(t, svc.Publish(ctx, queue.Job{Payload: []byte(`{"post_id":` + itoa(postID) + `}`), Attempts: 1, MaxAttempts: 5}))
	assert.Empty(t, alerts.keys)
	assert.Equal(t, 1, model.calls)

	var status, mediaID, permalink, text, errText string
	require.NoError(t, pool.QueryRow(ctx, `SELECT status, threads_media_id, permalink, text, error FROM threads_posts WHERE post_id=$1`, postID).
		Scan(&status, &mediaID, &permalink, &text, &errText))
	assert.Equal(t, "published", status)
	assert.Equal(t, "media-9", mediaID)
	assert.Equal(t, "https://www.threads.net/@ediag/post/9", permalink)
	assert.Empty(t, errText)
	assert.NotContains(t, text, "—")
	assert.NotContains(t, text, "…")
	assert.NotContains(t, text, "t.me/ediagNews")
	assert.NotContains(t, text, "Четвёртая")

	require.NoError(t, svc.Publish(ctx, queue.Job{Payload: []byte(`{"post_id":` + itoa(postID) + `}`), Attempts: 1, MaxAttempts: 5}))
	assert.Equal(t, 1, model.calls, "a mirrored story is not sent again")
	assert.Len(t, calls, 3)
}

func TestBudgetWaitsWithoutAnAlert(t *testing.T) {
	pool := testdb.Open(t)
	now := msk(2026, 12, 16, 12, 0)
	postID := seedPost(t, pool, "ednews", now.Add(-time.Hour), 0.5, 1, 0, 0, "", 1)
	alerts := &memAlerts{}
	svc := &Service{
		Pool: pool, LLM: &scriptLLM{err: llm.ErrBudgetExceeded}, Alerts: alerts,
		Log: slog.New(slog.DiscardHandler), Enabled: true, Clock: testClock(),
		Now: func() time.Time { return now }, EnvToken: "t", UserID: "u",
		Client: &Client{BaseURL: "http://127.0.0.1"},
	}
	err := svc.Publish(context.Background(), queue.Job{Payload: []byte(`{"post_id":` + itoa(postID) + `}`), Attempts: 1, MaxAttempts: 5})
	var retry *queue.RetryAt
	require.ErrorAs(t, err, &retry)
	assert.Contains(t, retry.Reason, "budget")
	assert.Empty(t, alerts.keys)
	var n int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM threads_posts`).Scan(&n))
	assert.Equal(t, 0, n, "budget skip does not claim the story")
}

func TestPublishFailureAlertsOnce(t *testing.T) {
	pool := testdb.Open(t)
	const token = "super-secret-token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"down access_token=`+token+`","code":1}}`, http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	now := msk(2026, 12, 16, 12, 0)
	postID := seedPost(t, pool, "ednews", now.Add(-time.Hour), 0.5, 3, 0, 0, "", 4)
	alerts := &memAlerts{}
	svc := &Service{
		Pool: pool, LLM: &scriptLLM{text: "Короткий факт про ставку, без лишних слов и оценок."},
		Alerts: alerts, Log: slog.New(slog.DiscardHandler),
		Client: &Client{BaseURL: srv.URL, HTTP: srv.Client()}, UserID: "user-1", EnvToken: token,
		Enabled: true, Clock: testClock(), Now: func() time.Time { return now },
	}
	ctx := context.Background()
	payload := []byte(`{"post_id":` + itoa(postID) + `}`)
	err := svc.Publish(ctx, queue.Job{Payload: payload, Attempts: 1, MaxAttempts: 5})
	require.Error(t, err)
	assert.Empty(t, alerts.keys, "a retryable error waits for the last attempt")

	require.NoError(t, svc.Publish(ctx, queue.Job{Payload: payload, Attempts: 5, MaxAttempts: 5}))
	require.Len(t, alerts.keys, 1)
	assert.Equal(t, "threads-publish-"+itoa(postID), alerts.keys[0])
	assert.NotContains(t, alerts.joined(), token)
	var status, errText string
	require.NoError(t, pool.QueryRow(ctx, `SELECT status, error FROM threads_posts WHERE post_id=$1`, postID).Scan(&status, &errText))
	assert.Equal(t, "failed", status)
	assert.NotContains(t, errText, token)
}

func TestStoredTokenWinsAndRefreshesWeekly(t *testing.T) {
	pool := testdb.Open(t)
	const oldTok = "old-secret-token"
	const envTok = "env-secret-token"
	now := msk(2026, 12, 16, 12, 0)
	var got string
	fail := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query().Get("access_token")
		if fail {
			http.Error(w, "expired "+got, http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `{"access_token":"fresh-secret-token","expires_in":5184000}`)
	}))
	t.Cleanup(srv.Close)
	ctx := context.Background()
	_, err := pool.Exec(ctx, `INSERT INTO threads_tokens (id, access_token, refreshed_at) VALUES (1,$1,$2)`, oldTok, now.Add(-8*24*time.Hour))
	require.NoError(t, err)
	alerts := &memAlerts{}
	svc := &Service{
		Pool: pool, Alerts: alerts, Log: slog.New(slog.DiscardHandler),
		Client: &Client{BaseURL: srv.URL, HTTP: srv.Client()}, EnvToken: envTok,
		Now: func() time.Time { return now },
	}
	tok, err := svc.token(ctx)
	require.NoError(t, err)
	assert.Equal(t, oldTok, got, "refresh uses the stored token, not the env value")
	assert.Equal(t, "fresh-secret-token", tok)
	assert.Empty(t, alerts.keys)
	var stored string
	require.NoError(t, pool.QueryRow(ctx, `SELECT access_token FROM threads_tokens WHERE id=1`).Scan(&stored))
	assert.Equal(t, "fresh-secret-token", stored)

	// A failed refresh alerts and keeps the stored token.
	fail = true
	_, err = pool.Exec(ctx, `UPDATE threads_tokens SET refreshed_at=$1, access_token=$2 WHERE id=1`, now.Add(-8*24*time.Hour), oldTok)
	require.NoError(t, err)
	tok, err = svc.token(ctx)
	require.NoError(t, err)
	assert.Equal(t, oldTok, tok)
	require.NotEmpty(t, alerts.keys)
	assert.Equal(t, "threads-token-refresh", alerts.keys[0])
	assert.NotContains(t, alerts.joined(), oldTok)
}

func TestEnsureQueuesOnePlanner(t *testing.T) {
	pool := testdb.Open(t)
	svc := &Service{Pool: pool, Enabled: true, Clock: testClock(), Now: func() time.Time { return msk(2026, 12, 16, 12, 0) }}
	ctx := context.Background()
	require.NoError(t, svc.Ensure(ctx))
	require.NoError(t, svc.Ensure(ctx))
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind=$1 AND status='queued'`, KindPlan).Scan(&n))
	assert.Equal(t, 1, n)
}

func TestTrailerStaysOffUntilConfigured(t *testing.T) {
	post := loadedPost{Link: "https://t.me/ediagNews/9"}
	assert.Empty(t, (&Service{}).trailer(post))
	on := &Service{AppendLink: true}
	assert.Equal(t, post.Link, on.trailer(post))
	assert.Equal(t, ChannelLink, on.trailer(loadedPost{}))
}

func TestNeedsRefreshWeekly(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	assert.False(t, needsRefresh(now, now.Add(-time.Hour), time.Time{}))
	assert.False(t, needsRefresh(now, now.Add(-48*time.Hour), now.Add(40*24*time.Hour)))
	assert.True(t, needsRefresh(now, now.Add(-8*24*time.Hour), now.Add(50*24*time.Hour)))
	assert.True(t, needsRefresh(now, now.Add(-48*time.Hour), now.Add(3*24*time.Hour)))
}

func itoa(n int64) string {
	return jsonNumber(n)
}

func jsonNumber(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
