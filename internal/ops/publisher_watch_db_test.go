package ops

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/timofey/newsroom/internal/config"
	"github.com/timofey/newsroom/internal/editorial"
	"github.com/timofey/newsroom/internal/testdb"
)

type memAlerts struct {
	keys []string
}

func (m *memAlerts) Raise(_ context.Context, key, _, _ string) {
	m.keys = append(m.keys, key)
}

func TestPublisherHealthCapAndOverdue(t *testing.T) {
	pool := testdb.Open(t)
	ctx := context.Background()
	loc, err := time.LoadLocation("Europe/Moscow")
	require.NoError(t, err)
	now := time.Date(2026, 12, 16, 15, 0, 0, 0, loc)
	publishedAt := now.Add(-3 * time.Hour)

	profiles := []editorial.Profile{
		watchProfile("ednews", 2, 30),
		watchProfile("edtech", 5, 35),
		watchProfile("edai", 1, 40),
	}
	for _, p := range profiles {
		_, err := pool.Exec(ctx, `INSERT INTO channels (id, chat, title) VALUES ($1,$2,$1)`, p.ID, p.Chat)
		require.NoError(t, err)
	}
	// ednews is at its cap with three overdue normal posts.
	insertPublishedN(t, ctx, pool, "ednews", 2, publishedAt)
	insertScheduledN(t, ctx, pool, "ednews", 3, false, now)
	// edtech still has room and two posts that can go out now.
	insertPublishedN(t, ctx, pool, "edtech", 1, publishedAt)
	insertScheduledN(t, ctx, pool, "edtech", 2, false, now)
	// edai is at its cap, but the waiting post is urgent and bypasses it.
	insertPublishedN(t, ctx, pool, "edai", 1, publishedAt)
	insertScheduledN(t, ctx, pool, "edai", 1, true, now)

	o := watchOps(pool, profiles)
	st := Status{Channels: []ChannelStatus{
		{ID: "ednews", LastPublished: &publishedAt},
		{ID: "edtech", LastPublished: &publishedAt},
		{ID: "edai", LastPublished: &publishedAt},
	}}
	h, err := o.publisherHealth(ctx, st, now)
	require.NoError(t, err)
	assert.Equal(t, 6, h.Overdue)
	assert.Equal(t, 3, h.Publishable, "edtech's two posts plus edai's urgent one")
	assert.Equal(t, 1, h.Accepting, "only edtech is under the cap inside the window")
	assert.True(t, h.Stuck())

	night := time.Date(2026, 12, 16, 23, 0, 0, 0, loc)
	h, err = o.publisherHealth(ctx, st, night)
	require.NoError(t, err)
	assert.Equal(t, 6, h.Overdue)
	assert.Equal(t, 1, h.Publishable, "only the urgent post bypasses a closed window")
	assert.Zero(t, h.Accepting)
	assert.False(t, h.Silent, "the window is closed, so the no-posts clock is not running")
}

func TestCheckNoPostsAllCappedNoOverdue(t *testing.T) {
	pool := testdb.Open(t)
	ctx := context.Background()
	loc, err := time.LoadLocation("Europe/Moscow")
	require.NoError(t, err)
	now := time.Date(2026, 12, 16, 15, 0, 0, 0, loc)
	publishedAt := now.Add(-4 * time.Hour)

	profiles := []editorial.Profile{
		watchProfile("ednews", 1, 30),
		watchProfile("edtech", 1, 35),
		watchProfile("edai", 1, 40),
	}
	var channels []ChannelStatus
	for _, p := range profiles {
		_, err := pool.Exec(ctx, `INSERT INTO channels (id, chat, title) VALUES ($1,$2,$1)`, p.ID, p.Chat)
		require.NoError(t, err)
		insertPublishedN(t, ctx, pool, p.ID, 1, publishedAt)
		channels = append(channels, ChannelStatus{ID: p.ID, LastPublished: &publishedAt})
	}
	alerts := &memAlerts{}
	o := watchOps(pool, profiles)
	o.Alerts = alerts
	o.checkNoPosts(ctx, Status{Channels: channels}, now)
	assert.Empty(t, alerts.keys, "every channel is at its cap and nothing is queued: that is a normal day, not an outage")

	h, err := o.publisherHealth(ctx, Status{Channels: channels}, now)
	require.NoError(t, err)
	assert.Zero(t, h.Overdue)
	assert.Zero(t, h.Publishable)
	assert.Zero(t, h.Accepting)
}

func TestCheckNoPostsUnderCapStillAlerts(t *testing.T) {
	pool := testdb.Open(t)
	ctx := context.Background()
	loc, err := time.LoadLocation("Europe/Moscow")
	require.NoError(t, err)
	now := time.Date(2026, 12, 16, 15, 0, 0, 0, loc)
	publishedAt := now.Add(-4 * time.Hour)
	prof := watchProfile("ednews", 10, 30)
	_, err = pool.Exec(ctx, `INSERT INTO channels (id, chat, title) VALUES ('ednews','@ediagNews','ednews')`)
	require.NoError(t, err)
	insertPublishedN(t, ctx, pool, "ednews", 1, publishedAt)

	alerts := &memAlerts{}
	o := watchOps(pool, []editorial.Profile{prof})
	o.Alerts = alerts
	st := Status{Channels: []ChannelStatus{{ID: "ednews", LastPublished: &publishedAt}}}
	o.checkNoPosts(ctx, st, now)
	assert.Equal(t, []string{"no-posts"}, alerts.keys)

	// The same channel outside the window must not alert, cap or not.
	alerts.keys = nil
	night := time.Date(2026, 12, 16, 23, 0, 0, 0, loc)
	o.checkNoPosts(ctx, st, night)
	assert.Empty(t, alerts.keys)
}

func watchProfile(id string, cap, interval int) editorial.Profile {
	return editorial.Profile{
		ID: id, Chat: "@" + id, Title: id, Timezone: "Europe/Moscow",
		Window:              editorial.Window{Start: "08:00", End: "22:00"},
		MaxPostsPerDay:      cap,
		MinIntervalMinutes:  interval,
		UrgentMinImportance: 0.8,
	}
}

func watchOps(pool *pgxpool.Pool, profiles []editorial.Profile) *Ops {
	return &Ops{
		Pool: pool, Profiles: profiles,
		Cfg: &config.Config{NoPostsAlertAfter: 90 * time.Minute, Timezone: "Europe/Moscow"},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func insertPublishedN(t *testing.T, ctx context.Context, pool *pgxpool.Pool, channel string, n int, at time.Time) {
	t.Helper()
	for range n {
		var sid int64
		require.NoError(t, pool.QueryRow(ctx, `INSERT INTO stories (title, status) VALUES ('old','routed') RETURNING id`).Scan(&sid))
		_, err := pool.Exec(ctx, `INSERT INTO posts (story_id, channel_id, text, status, not_before, expires_at, published_at)
			VALUES ($1,$2,'вышло','published',$3,$4,$3)`, sid, channel, at, at.Add(12*time.Hour))
		require.NoError(t, err)
	}
}

func insertScheduledN(t *testing.T, ctx context.Context, pool *pgxpool.Pool, channel string, n int, urgent bool, now time.Time) {
	t.Helper()
	for range n {
		var sid int64
		require.NoError(t, pool.QueryRow(ctx, `INSERT INTO stories (title, status) VALUES ('due','routed') RETURNING id`).Scan(&sid))
		_, err := pool.Exec(ctx, `INSERT INTO posts (story_id, channel_id, text, status, urgent, not_before, expires_at)
			VALUES ($1,$2,'ждёт','scheduled',$3,$4,$5)`, sid, channel, urgent, now.Add(-time.Hour), now.Add(12*time.Hour))
		require.NoError(t, err)
	}
}
