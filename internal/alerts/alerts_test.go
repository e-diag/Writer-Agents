package alerts_test

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/timofey/newsroom/internal/alerts"
	"github.com/timofey/newsroom/internal/telegram"
	"github.com/timofey/newsroom/internal/telegram/telegramtest"
	"github.com/timofey/newsroom/internal/testdb"
)

func TestRaise(t *testing.T) {
	pool := testdb.Open(t)
	tg := telegramtest.New(t)
	a := alerts.New(pool, telegram.New(tg.Token, tg.URL), 555, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()

	a.Raise(ctx, "collector-auth", alerts.Critical, "нужен вход <в аккаунт>")
	a.Raise(ctx, "collector-auth", alerts.Critical, "повтор")
	a.Raise(ctx, "no-sources", alerts.Warning, "нет источников")

	sent := tg.Calls("sendMessage")
	require.Len(t, sent, 1, "cooldown suppresses repeats, warnings are not sent")
	assert.Equal(t, "555", sent[0].Params["chat_id"])
	assert.Contains(t, sent[0].Params["text"], "&lt;в аккаунт&gt;")

	var n, delivered int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*), count(delivered_at) FROM alerts`).Scan(&n, &delivered))
	assert.Equal(t, 2, n)
	assert.Equal(t, 1, delivered)
}

func TestLLMBudgetOncePerUTCDay(t *testing.T) {
	pool := testdb.Open(t)
	tg := telegramtest.New(t)
	a := alerts.New(pool, telegram.New(tg.Token, tg.URL), 555, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()

	_, err := pool.Exec(ctx, `
		INSERT INTO alerts (key, severity, message, created_at, delivered_at)
		VALUES ('llm-budget', 'critical', 'вчера',
			(date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC') - interval '1 minute',
			(date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC') - interval '1 minute')`)
	require.NoError(t, err)

	a.Raise(ctx, "llm-budget", alerts.Critical, "лимит на сегодня")
	a.Raise(ctx, "llm-budget", alerts.Critical, "повтор в ту же минуту")
	_, err = pool.Exec(ctx, `
		UPDATE alerts SET created_at = GREATEST(
			(date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC') + interval '1 second',
			now() - interval '3 hours')
		WHERE key='llm-budget' AND message='лимит на сегодня'`)
	require.NoError(t, err)
	a.Raise(ctx, "llm-budget", alerts.Critical, "повтор через несколько часов, но в те же сутки UTC")

	assert.Len(t, tg.Calls("sendMessage"), 1, "one llm-budget alert per UTC day, including after the 30 minute cooldown")
	var today int
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT count(*) FROM alerts
		WHERE key='llm-budget'
		  AND created_at >= (date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')`).Scan(&today))
	assert.Equal(t, 1, today)
}
