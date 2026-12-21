package moderation

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/timofey/newsroom/internal/strayclash"
	"github.com/timofey/newsroom/internal/telegram"
)

// StatusFunc returns a short human readable status for /status.
type StatusFunc func(ctx context.Context) string

// PauseFunc pauses or resumes a channel ("" means all channels).
type PauseFunc func(ctx context.Context, channelID string, paused bool) error

// AdminBot long-polls the bot for button presses and admin commands.
type AdminBot struct {
	Svc    *Service
	Stray  *strayclash.Service
	Status StatusFunc
	Pause  PauseFunc
}

// Run polls until ctx is cancelled.
func (a *AdminBot) Run(ctx context.Context) {
	offset := a.loadOffset(ctx)
	for ctx.Err() == nil {
		ups, err := a.Svc.Bot.GetUpdates(ctx, offset, 50)
		if err != nil {
			if ctx.Err() == nil {
				a.Svc.Log.Warn("getUpdates", "err", err)
				time.Sleep(5 * time.Second)
			}
			continue
		}
		for _, u := range ups {
			a.handle(ctx, u)
			offset = u.UpdateID + 1
		}
		if len(ups) > 0 {
			a.saveOffset(ctx, offset)
		}
	}
}

func (a *AdminBot) handle(ctx context.Context, u telegram.Update) {
	bot := a.Svc.Bot
	if cq := u.CallbackQuery; cq != nil {
		if a.Stray != nil && strings.HasPrefix(cq.Data, "stray:") && cq.Message != nil {
			result := a.Stray.Callback(ctx, cq.From.ID, cq.Message.Chat.ID, cq.Message.MessageID, cq.Data)
			_ = bot.AnswerCallback(ctx, cq.ID, result)
			return
		}
		parts := strings.Split(cq.Data, ":")
		if len(parts) != 3 || parts[0] != "del" {
			_ = bot.AnswerCallback(ctx, cq.ID, "")
			return
		}
		id, _ := strconv.ParseInt(parts[2], 10, 64)
		result, err := a.Svc.Decide(ctx, id, parts[1] == "yes", cq.From.ID)
		if err != nil {
			_ = bot.AnswerCallback(ctx, cq.ID, "Ошибка: "+err.Error())
			return
		}
		_ = bot.AnswerCallback(ctx, cq.ID, result)
		if cq.Message != nil {
			_ = bot.EditText(ctx, cq.Message.Chat.ID, cq.Message.MessageID, fmt.Sprintf("Запрос #%d: %s", id, result))
		}
		return
	}
	m := u.Message
	if a.Stray != nil && m != nil && m.From != nil && m.ReplyTo != nil && m.Text != "" && !strings.HasPrefix(m.Text, "/") {
		if result := a.Stray.Reply(ctx, m.From.ID, m.Chat.ID, m.ReplyTo.MessageID, m.Text); result != "" {
			_, _ = bot.SendPlain(ctx, strconv.FormatInt(m.Chat.ID, 10), result)
		}
		return
	}
	if m == nil || m.From == nil || !strings.HasPrefix(m.Text, "/") {
		return
	}
	chat := strconv.FormatInt(m.Chat.ID, 10)
	fields := strings.Fields(m.Text)
	cmd := strings.SplitN(fields[0], "@", 2)[0]
	if cmd == "/start" || cmd == "/id" {
		// Lets the owner learn the ids needed for ADMIN_TELEGRAM_USER_IDS and
		// ALERT_TELEGRAM_CHAT_ID. Reveals nothing but the sender's own ids.
		_, _ = bot.SendPlain(ctx, chat, fmt.Sprintf("user id: %d\nchat id: %d", m.From.ID, m.Chat.ID))
		return
	}
	if !a.Svc.Cfg.IsAdmin(m.From.ID) {
		return // silently ignore everyone else
	}
	arg := ""
	if len(fields) > 1 {
		arg = fields[1]
	}
	switch cmd {
	case "/plan_stray", "/stray_status":
		if a.Stray == nil || m.Chat.ID != a.Svc.Cfg.AlertChatID {
			return
		}
		if cmd == "/stray_status" {
			_, _ = bot.SendPlain(ctx, chat, a.Stray.Status(ctx))
			return
		}
		if arg == "" {
			arg = a.Stray.Tomorrow()
		}
		if _, err := time.Parse(time.DateOnly, arg); err != nil {
			_, _ = bot.SendPlain(ctx, chat, "Формат даты YYYY-MM-DD")
			return
		}
		go func() {
			result := "План готов " + arg
			if err := a.Stray.Plan(ctx, arg); err != nil {
				result = "Не удалось подготовить план"
			}
			_, _ = bot.SendPlain(ctx, chat, result)
		}()
	case "/status":
		_, _ = bot.SendPlain(ctx, chat, a.Status(ctx))
	case "/pause", "/resume":
		if err := a.Pause(ctx, arg, cmd == "/pause"); err != nil {
			_, _ = bot.SendPlain(ctx, chat, "Ошибка: "+err.Error())
			return
		}
		target := arg
		if target == "" {
			target = "все каналы"
		}
		_, _ = bot.SendPlain(ctx, chat, strings.TrimPrefix(cmd, "/")+": "+target)
	default:
		_, _ = bot.SendPlain(ctx, chat, "Команды: /status, /pause [канал], /resume [канал], /id")
	}
}

func (a *AdminBot) loadOffset(ctx context.Context) int64 {
	var raw []byte
	if err := a.Svc.Pool.QueryRow(ctx, `SELECT value FROM kv WHERE key='bot_offset'`).Scan(&raw); err != nil {
		return 0
	}
	var v int64
	_ = json.Unmarshal(raw, &v)
	return v
}

func (a *AdminBot) saveOffset(ctx context.Context, offset int64) {
	_, _ = a.Svc.Pool.Exec(ctx, `INSERT INTO kv (key, value) VALUES ('bot_offset', $1) ON CONFLICT (key) DO UPDATE SET value=$1, updated_at=now()`, strconv.FormatInt(offset, 10))
}
