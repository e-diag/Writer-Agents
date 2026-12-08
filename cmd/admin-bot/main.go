package main

import (
	"context"

	"github.com/timofey/newsroom/internal/infrastructure/telegram"
	"github.com/timofey/newsroom/internal/infrastructure/telegram/bot"
	"github.com/timofey/newsroom/internal/platform"
)

func main() {
	const name = "admin-bot"
	platform.Run(name, func(ctx context.Context, rt *platform.Runtime) error {
		if rt.Config.TelegramBotToken == "" {
			rt.Log.Error("TELEGRAM_BOT_TOKEN is required")
			return context.Canceled
		}
		tg, err := telegram.NewBotClient(rt.Config.TelegramBotToken)
		if err != nil {
			return err
		}
		api := bot.NewAPIClient(rt.Config.APIGatewayURL)
		adminBot := bot.New(tg.API(), api, rt.Config.AdminTelegramIDs)
		return adminBot.Run(ctx)
	})
}
