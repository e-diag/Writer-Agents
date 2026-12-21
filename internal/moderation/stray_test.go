package moderation

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/timofey/newsroom/internal/config"
	"github.com/timofey/newsroom/internal/strayclash"
	"github.com/timofey/newsroom/internal/telegram"
	"github.com/timofey/newsroom/internal/telegram/telegramtest"
)

func TestStrayCallbacks(t *testing.T) {
	server := telegramtest.New(t)
	bot := telegram.New(server.Token, server.URL)
	cfg := &config.Config{AdminUserIDs: []int64{7}, AlertChatID: 42, StrayModel: config.StrayAstra, Timezone: "Europe/Moscow"}
	stray, err := strayclash.New(cfg, nil, bot, nil)
	require.NoError(t, err)
	admin := AdminBot{Svc: &Service{Cfg: cfg, Bot: bot}, Stray: stray}
	var update telegram.Update
	require.NoError(t, json.Unmarshal([]byte(`{"callback_query":{"id":"a","from":{"id":7},"data":"stray:edit:11","message":{"message_id":12,"chat":{"id":42}}}}`), &update))
	admin.handle(t.Context(), update)
	update.CallbackQuery.From.ID = 8
	update.CallbackQuery.Data = "stray:approve:11"
	admin.handle(t.Context(), update)
	calls := server.Calls("answerCallbackQuery")
	require.Len(t, calls, 2)
	require.Contains(t, calls[0].Params["text"], "Ответьте")
	require.Equal(t, "Нет доступа", calls[1].Params["text"])
}
