package telegram_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/timofey/newsroom/internal/telegram"
	"github.com/timofey/newsroom/internal/telegram/telegramtest"
)

func TestSendAndErrors(t *testing.T) {
	srv := telegramtest.New(t)
	bot := telegram.New(srv.Token, srv.URL)
	ctx := context.Background()

	m, err := bot.SendText(ctx, "@ediagNews", "<b>hi</b>", nil)
	require.NoError(t, err)
	assert.NotZero(t, m.MessageID)
	call := srv.Calls("sendMessage")[0]
	assert.Equal(t, "@ediagNews", call.Params["chat_id"])
	assert.Equal(t, "HTML", call.Params["parse_mode"])
	_, err = bot.SendText(ctx, "@ediagNews", "<b>upd</b>", nil, telegram.SendOpts{ReplyTo: 42})
	require.NoError(t, err)
	reply := srv.Calls("sendMessage")[1].Params["reply_parameters"]
	assert.Contains(t, reply, `"message_id":42`)
	assert.Contains(t, reply, `"allow_sending_without_reply":true`)

	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.jpg"), filepath.Join(dir, "b.mp4")
	require.NoError(t, os.WriteFile(a, []byte("jpg"), 0o644))
	require.NoError(t, os.WriteFile(b, []byte("mp4"), 0o644))
	_, err = bot.SendMedia(ctx, "@x", telegram.Media{Kind: "photo", Path: a}, "cap")
	require.NoError(t, err)
	assert.Equal(t, []string{"photo"}, srv.Calls("sendPhoto")[0].Files)
	msgs, err := bot.SendAlbum(ctx, "@x", []telegram.Media{{Kind: "photo", Path: a}, {Kind: "video", Path: b}}, "cap")
	require.NoError(t, err)
	assert.Len(t, msgs, 2)
	assert.ElementsMatch(t, []string{"file0", "file1"}, srv.Calls("sendMediaGroup")[0].Files)
	_, err = bot.SendAlbum(ctx, "@x", []telegram.Media{{Kind: "photo", Path: a}}, "")
	assert.Error(t, err)

	srv.Fail("sendMessage", telegramtest.Failure{Code: 429, Description: "Too Many Requests", RetryAfter: 7, Times: 1})
	_, err = bot.SendText(ctx, "@x", "t", nil)
	var api *telegram.APIError
	require.True(t, errors.As(err, &api))
	assert.Equal(t, 7, api.RetryAfter)
	assert.True(t, telegram.IsRetryable(err))

	srv.Fail("sendMessage", telegramtest.Failure{Code: 400, Description: "Bad Request: can't parse entities: unexpected end tag", Times: 1})
	_, err = bot.SendText(ctx, "@x", "t", nil)
	assert.True(t, telegram.IsParseError(err))
	assert.False(t, telegram.IsRetryable(err))

	srv.Fail("sendMessage", telegramtest.Failure{Code: 403, Description: "Forbidden: bot is not a member of the channel chat", Times: 1})
	_, err = bot.SendText(ctx, "@x", "t", nil)
	assert.True(t, telegram.IsPermissionError(err))

	cm, err := bot.GetChatMember(ctx, "@x", 42)
	require.NoError(t, err)
	assert.True(t, cm.CanDelete)
}

func TestTokenNotLeaked(t *testing.T) {
	bot := telegram.New("999:SECRET", "http://127.0.0.1:1")
	_, err := bot.GetMe(context.Background())
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "SECRET")
}
