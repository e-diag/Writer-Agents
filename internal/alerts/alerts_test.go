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
