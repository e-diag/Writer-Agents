package main

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/timofey/newsroom/internal/application/editorial"
	"github.com/timofey/newsroom/internal/application/messages"
	"github.com/timofey/newsroom/internal/infrastructure/postgres"
	"github.com/timofey/newsroom/internal/infrastructure/telegram"
	"github.com/timofey/newsroom/internal/platform"
)

func main() {
	const name = "publisher"
	platform.Run(name, func(ctx context.Context, rt *platform.Runtime) error {
		drafts := postgres.NewDraftRepository(rt.Pool)
		pubs := postgres.NewPublicationRepository(rt.Pool)
		channels := postgres.NewChannelRepository(rt.Pool)
		events := postgres.NewEventRepository(rt.Pool)

		var tg editorial.TelegramPublisher
		if rt.Config.TelegramBotToken != "" {
			client, err := telegram.NewBotClient(rt.Config.TelegramBotToken)
			if err != nil {
				return err
			}
			tg = client
		} else {
			tg = telegram.NewNoopPublisher()
		}

		uc := editorial.NewPublishDraftUseCase(drafts, pubs, channels, events, tg, rt.Outbox(), name)

		var wg sync.WaitGroup
		platform.StartOutboxRelay(ctx, rt, &wg)

		err := rt.Consumer.Subscribe(editorial.SubjectDraftReady, "publisher", func(cctx context.Context, data []byte) error {
			var msg messages.DraftReady
			if err := json.Unmarshal(data, &msg); err != nil {
				return err
			}
			return rt.Idempotency.Run(cctx, name, msg.DraftID.String(), func(inner context.Context) error {
				return uc.Handle(inner, msg)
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
