package telegram

import (
	"context"
	"fmt"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

type BotClient struct {
	bot *tgbotapi.BotAPI
}

func NewBotClient(token string) (*BotClient, error) {
	bot, err := tgbotapi.NewBotAPI(token)
	if err != nil {
		return nil, fmt.Errorf("telegram bot: %w", err)
	}
	return &BotClient{bot: bot}, nil
}

func (c *BotClient) SendHTML(ctx context.Context, channelID int64, text, parseMode string) (int64, error) {
	_ = ctx
	if parseMode == "" {
		parseMode = "HTML"
	}
	msg := tgbotapi.NewMessage(channelID, text)
	msg.ParseMode = parseMode
	sent, err := c.bot.Send(msg)
	if err != nil {
		return 0, err
	}
	return int64(sent.MessageID), nil
}

func (c *BotClient) GetMessageStats(ctx context.Context, channelID, messageID int64) (views, forwards int, reactions map[string]int, err error) {
	_ = ctx
	_ = channelID
	_ = messageID
	return 0, 0, map[string]int{}, nil
}

func (c *BotClient) API() *tgbotapi.BotAPI {
	return c.bot
}
