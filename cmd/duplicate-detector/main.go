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

const serviceName = "duplicate-detector"

func main() {
	platform.Run(serviceName, func(ctx context.Context, rt *platform.Runtime) error {
		ai := openrouter.NewClient(rt.Config)
		events := postgres.NewEventRepository(rt.Pool)
		sources := postgres.NewSourceRepository(rt.Pool)
		resolve := editorial.NewResolveSourceUseCase(sources)
		uc := editorial.NewDetectDuplicateUseCase(events, rt.TransientText(), ai, rt.Outbox(), rt.Config, serviceName)

		var wg sync.WaitGroup
		platform.StartOutboxRelay(ctx, rt, &wg)
		platform.LogSubscribe(rt.Log, editorial.SubjectIngestSignalReceived)

		err := rt.Consumer.Subscribe(editorial.SubjectIngestSignalReceived, "duplicate-detector", func(cctx context.Context, data []byte) error {
			var signal messages.IngestSignal
			if err := json.Unmarshal(data, &signal); err != nil {
				return err
			}
			return rt.Idempotency.Run(cctx, serviceName, signal.IdempotencyKey, func(inner context.Context) error {
				if err := resolve.Resolve(inner, &signal); err != nil {
					return err
				}
				return uc.Handle(inner, signal)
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
