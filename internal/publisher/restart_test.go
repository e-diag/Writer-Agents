package publisher

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/timofey/newsroom/internal/editorial"
	"github.com/timofey/newsroom/internal/telegram"
	"github.com/timofey/newsroom/internal/telegram/telegramtest"
	"github.com/timofey/newsroom/internal/testdb"
)

type nopAlert struct{}

func (nopAlert) Raise(context.Context, string, string, string) {}

func TestDetachedContextIgnoresCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sctx, stop := detached(ctx, time.Second)
	defer stop()
	require.NoError(t, sctx.Err())
	dctx, stopStatus := detached(ctx, time.Second)
	defer stopStatus()
	require.NoError(t, dctx.Err())
}

func TestRestartDuringSendDoesNotCancel(t *testing.T) {
	pool := testdb.Open(t)
	tg := telegramtest.New(t)
	started, release := tg.Hold("sendMessage")
	defer release()
	id := insertDuePost(t, pool)
	pub := testPublisher(pool, tg)

	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		pub.Run(runCtx)
		close(done)
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("send did not start")
	}
	pub.RestartLoop()
	release()

	status, lastErr := waitPostSettled(t, pool, id)
	assert.Equal(t, "published", status, "last_error=%s", lastErr)
	assert.Empty(t, lastErr)
	assert.Len(t, tg.Calls("sendMessage"), 1, "the in-flight send is not repeated")

	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("publisher did not stop")
	}
}

func TestStatusUpdateSurvivesCancelledLoop(t *testing.T) {
	pool := testdb.Open(t)
	tg := telegramtest.New(t)
	started, release := tg.Hold("sendMessage")
	defer release()
	id := insertDuePost(t, pool)
	pub := testPublisher(pool, tg)

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- pub.Tick(ctx) }()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("send did not start")
	}
	// The loop context dies while Telegram is still in flight. The send then
	// fails for a non-retryable reason. The status write must still land.
	cancel()
	tg.Fail("sendMessage", telegramtest.Failure{Code: 400, Description: "Bad Request: message is not valid"})
	release()

	require.NoError(t, <-errCh)
	var status, lastErr string
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT status, last_error FROM posts WHERE id=$1`, id).Scan(&status, &lastErr))
	assert.Equal(t, "failed", status)
	assert.NotContains(t, lastErr, "context canceled")
	assert.Contains(t, lastErr, "message is not valid")
}

func testPublisher(pool *pgxpool.Pool, tg *telegramtest.Server) *Publisher {
	return &Publisher{
		Pool: pool,
		Bot:  telegram.New(tg.Token, tg.URL),
		Profiles: []editorial.Profile{{
			ID: "ednews", Chat: "@ediagNews", Title: "eDNews", Signature: "eDNews",
			Timezone:       "Europe/Moscow",
			Window:         editorial.Window{Start: "00:00", End: "00:00"},
			MaxPostsPerDay: 10, MinIntervalMinutes: 30,
		}},
		Alerts:   nopAlert{},
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Interval: time.Hour,
		Now:      time.Now,
	}
}

func insertDuePost(t *testing.T, pool *pgxpool.Pool) int64 {
	t.Helper()
	ctx := context.Background()
	_, err := pool.Exec(ctx, `INSERT INTO channels (id, chat, title) VALUES ('ednews', '@ediagNews', 'eDNews')`)
	require.NoError(t, err)
	var storyID, id int64
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO stories (title, status) VALUES ('s','routed') RETURNING id`).Scan(&storyID))
	now := time.Now()
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO posts (story_id, channel_id, text, status, not_before, expires_at)
		VALUES ($1,'ednews','Текст новости','scheduled',$2,$3) RETURNING id`,
		storyID, now.Add(-time.Minute), now.Add(6*time.Hour)).Scan(&id))
	return id
}

func waitPostSettled(t *testing.T, pool *pgxpool.Pool, id int64) (string, string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var status, lastErr string
	for {
		err := pool.QueryRow(context.Background(), `SELECT status, last_error FROM posts WHERE id=$1`, id).Scan(&status, &lastErr)
		require.NoError(t, err)
		if status != "sending" && status != "scheduled" {
			return status, lastErr
		}
		if time.Now().After(deadline) {
			t.Fatalf("post stayed %s (%s)", status, lastErr)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
