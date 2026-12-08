package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

type APIClient struct {
	baseURL    string
	httpClient *http.Client
}

func NewAPIClient(baseURL string) *APIClient {
	return &APIClient{baseURL: strings.TrimRight(baseURL, "/"), httpClient: http.DefaultClient}
}

func (c *APIClient) Get(ctx context.Context, path string, dest any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("api %s: %s", resp.Status, string(body))
	}
	return json.NewDecoder(resp.Body).Decode(dest)
}

type Bot struct {
	tg     *tgbotapi.BotAPI
	api    *APIClient
	admins []int64
}

func New(tg *tgbotapi.BotAPI, api *APIClient, admins []int64) *Bot {
	return &Bot{tg: tg, api: api, admins: admins}
}

func (b *Bot) Run(ctx context.Context) error {
	u := tgbotapi.NewUpdate(0)
	u.Timeout = 60
	updates := b.tg.GetUpdatesChan(u)

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case update := <-updates:
			if update.CallbackQuery != nil {
				b.handleCallback(ctx, update.CallbackQuery)
				continue
			}
			if update.Message == nil {
				continue
			}
			if !b.isAdmin(update.Message.From.ID) {
				b.send(update.Message.Chat.ID, "⛔ Доступ запрещён")
				continue
			}
			if update.Message.IsCommand() {
				switch update.Message.Command() {
				case "start", "menu":
					b.sendMenu(update.Message.Chat.ID)
				default:
					b.send(update.Message.Chat.ID, "Используйте /menu")
				}
			}
		}
	}
}

func (b *Bot) isAdmin(userID int64) bool {
	if len(b.admins) == 0 {
		return true
	}
	return slices.Contains(b.admins, userID)
}

func (b *Bot) sendMenu(chatID int64) {
	keyboard := tgbotapi.NewInlineKeyboardMarkup(
		tgbotapi.NewInlineKeyboardRow(
			btn("📢 Каналы", "menu:channels"),
			btn("📥 Источники", "menu:sources"),
		),
		tgbotapi.NewInlineKeyboardRow(
			btn("🤖 AI", "menu:ai"),
			btn("📝 Черновики", "menu:drafts"),
		),
		tgbotapi.NewInlineKeyboardRow(
			btn("📚 История", "menu:history"),
			btn("📊 Статистика", "menu:stats"),
		),
		tgbotapi.NewInlineKeyboardRow(
			btn("⚙ Настройки", "menu:settings"),
			btn("👥 Администраторы", "menu:admins"),
		),
		tgbotapi.NewInlineKeyboardRow(btn("📋 Логи", "menu:logs")),
	)
	msg := tgbotapi.NewMessage(chatID, "🏠 AI Newsroom — главное меню")
	msg.ReplyMarkup = keyboard
	_, _ = b.tg.Send(msg)
}

func btn(text, data string) tgbotapi.InlineKeyboardButton {
	return tgbotapi.NewInlineKeyboardButtonData(text, data)
}

func (b *Bot) handleCallback(ctx context.Context, q *tgbotapi.CallbackQuery) {
	if !b.isAdmin(q.From.ID) {
		return
	}
	chatID := q.Message.Chat.ID

	switch q.Data {
	case "menu:channels":
		b.showChannels(ctx, chatID)
	case "menu:sources":
		b.showSources(ctx, chatID)
	case "menu:drafts":
		b.send(chatID, "📝 Черновики: GET /api/v1/drafts?channel_id={uuid}")
	case "menu:history":
		b.showHistory(ctx, chatID)
	case "menu:stats":
		b.send(chatID, "📊 Статистика собирается сервисом analytics.")
	case "menu:settings":
		b.send(chatID, "⚙ Настройки через .env и API Gateway.")
	case "menu:admins":
		b.showAdmins(ctx, chatID)
	case "menu:ai":
		b.send(chatID, "🤖 AI через OpenRouter: duplicate, merge, fact-checker, editor, formatter, publisher, memory.")
	case "menu:logs":
		b.send(chatID, "📋 Structured JSON logs в каждом сервисе.")
	default:
		b.send(chatID, "Неизвестная команда")
	}

	callback := tgbotapi.NewCallback(q.ID, "")
	_, _ = b.tg.Request(callback)
}

func (b *Bot) showChannels(ctx context.Context, chatID int64) {
	var channels []struct {
		ID          string `json:"id"`
		Title       string `json:"title"`
		AutoPublish bool   `json:"auto_publish"`
	}
	if err := b.api.Get(ctx, "/api/v1/channels", &channels); err != nil {
		b.send(chatID, "Ошибка: "+err.Error())
		return
	}
	if len(channels) == 0 {
		b.send(chatID, "📢 Каналов нет. POST /api/v1/channels")
		return
	}
	var sb strings.Builder
	sb.WriteString("📢 Каналы:\n\n")
	for _, ch := range channels {
		auto := "❌"
		if ch.AutoPublish {
			auto = "✅"
		}
		sb.WriteString(fmt.Sprintf("• %s (%s) autopublish: %s\n", ch.Title, ch.ID, auto))
	}
	b.send(chatID, sb.String())
}

func (b *Bot) showSources(ctx context.Context, chatID int64) {
	var sources []struct {
		ID       string `json:"id"`
		Title    string `json:"title"`
		Username string `json:"username"`
	}
	if err := b.api.Get(ctx, "/api/v1/sources", &sources); err != nil {
		b.send(chatID, "Ошибка: "+err.Error())
		return
	}
	if len(sources) == 0 {
		b.send(chatID, "📥 Источники появятся после telethon-collector.")
		return
	}
	var sb strings.Builder
	sb.WriteString("📥 Источники:\n\n")
	for _, s := range sources {
		sb.WriteString(fmt.Sprintf("• %s @%s\n", s.Title, s.Username))
	}
	b.send(chatID, sb.String())
}

func (b *Bot) showHistory(ctx context.Context, chatID int64) {
	var events []struct {
		Title string `json:"title"`
	}
	if err := b.api.Get(ctx, "/api/v1/events?state=ready", &events); err != nil {
		b.send(chatID, "Ошибка: "+err.Error())
		return
	}
	var sb strings.Builder
	sb.WriteString("📚 Готовые события:\n\n")
	for _, e := range events {
		sb.WriteString("• " + e.Title + "\n")
	}
	b.send(chatID, sb.String())
}

func (b *Bot) showAdmins(ctx context.Context, chatID int64) {
	var admins []struct {
		Username       string `json:"username"`
		TelegramUserID int64  `json:"telegram_user_id"`
		Role           string `json:"role"`
	}
	if err := b.api.Get(ctx, "/api/v1/admins", &admins); err != nil {
		b.send(chatID, "Ошибка: "+err.Error())
		return
	}
	var sb strings.Builder
	sb.WriteString("👥 Администраторы:\n\n")
	for _, a := range admins {
		sb.WriteString(fmt.Sprintf("• @%s — %s\n", a.Username, a.Role))
	}
	b.send(chatID, sb.String())
}

func (b *Bot) send(chatID int64, text string) {
	msg := tgbotapi.NewMessage(chatID, text)
	_, _ = b.tg.Send(msg)
}
