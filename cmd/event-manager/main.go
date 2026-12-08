package main

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/timofey/newsroom/internal/application/editorial"
	"github.com/timofey/newsroom/internal/infrastructure/postgres"
	"github.com/timofey/newsroom/internal/platform"
)

const serviceName = "event-manager"

func main() {
	platform.Run(serviceName, func(ctx context.Context, rt *platform.Runtime) error {
		events := postgres.NewEventRepository(rt.Pool)
		uc := editorial.NewManageEventUseCase(events, rt.Outbox(), serviceName)

		var wg sync.WaitGroup
		platform.StartOutboxRelay(ctx, rt, &wg)
		platform.LogSubscribe(rt.Log, editorial.SubjectDuplicateResolved)

		err := rt.Consumer.Subscribe(editorial.SubjectDuplicateResolved, "event-manager", func(cctx context.Context, data []byte) error {
			var msg editorial.DuplicateResolvedMessage
			if err := json.Unmarshal(data, &msg); err != nil {
				return err
			}
			return rt.Idempotency.Run(cctx, serviceName, msg.IdempotencyKey, func(inner context.Context) error {
				return uc.HandleDuplicateResolved(inner, msg)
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
