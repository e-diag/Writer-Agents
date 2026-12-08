package main

import (
	"context"
	"encoding/json"
	"sync"

	appanalytics "github.com/timofey/newsroom/internal/application/analytics"
	"github.com/timofey/newsroom/internal/application/editorial"
	"github.com/timofey/newsroom/internal/application/messages"
	"github.com/timofey/newsroom/internal/infrastructure/postgres"
	"github.com/timofey/newsroom/internal/infrastructure/telegram"
	"github.com/timofey/newsroom/internal/platform"
)

func main() {
	const name = "analytics"
	platform.Run(name, func(ctx context.Context, rt *platform.Runtime) error {
		analyticsRepo := postgres.NewAnalyticsRepository(rt.Pool)
		pubs := postgres.NewPublicationRepository(rt.Pool)
		uc := appanalytics.NewCollectUseCase(analyticsRepo, pubs, rt.Outbox())

		var stats appanalytics.StatsProvider
		if rt.Config.TelegramBotToken != "" {
			client, err := telegram.NewBotClient(rt.Config.TelegramBotToken)
			if err == nil {
				stats = client
			}
		}

		var wg sync.WaitGroup
		platform.StartOutboxRelay(ctx, rt, &wg)

		err := rt.Consumer.Subscribe(editorial.SubjectPublicationCompleted, "analytics", func(cctx context.Context, data []byte) error {
			var msg messages.PublicationCompleted
			if err := json.Unmarshal(data, &msg); err != nil {
				return err
			}
			return rt.Idempotency.Run(cctx, name, msg.PublicationID.String(), func(inner context.Context) error {
				return uc.Handle(inner, msg, stats)
			})
		})
		if err != nil {
			return err
		}
		<-ctx.Done()
		wg.Wait()
		return ctx.Err()
	})
}
