package main

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/timofey/newsroom/internal/application/editorial"
	"github.com/timofey/newsroom/internal/application/messages"
	"github.com/timofey/newsroom/internal/infrastructure/openrouter"
	"github.com/timofey/newsroom/internal/infrastructure/postgres"
	"github.com/timofey/newsroom/internal/platform"
)

func main() {
	const name = "formatter"
	platform.Run(name, func(ctx context.Context, rt *platform.Runtime) error {
		ai := openrouter.NewClient(rt.Config)
		events := postgres.NewEventRepository(rt.Pool)
		drafts := postgres.NewDraftRepository(rt.Pool)
		channels := postgres.NewChannelRepository(rt.Pool)
		uc := editorial.NewFormatDraftUseCase(events, drafts, channels, ai, rt.Outbox(), name)

		var wg sync.WaitGroup
		platform.StartOutboxRelay(ctx, rt, &wg)

		err := rt.Consumer.Subscribe(editorial.SubjectEventEdited, "formatter", func(cctx context.Context, data []byte) error {
			var msg messages.EventPayload
			if err := json.Unmarshal(data, &msg); err != nil {
				return err
			}
			return rt.Idempotency.Run(cctx, name, msg.EventID.String(), func(inner context.Context) error {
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
