package main

import (
	"context"
	"encoding/json"
	"strconv"
	"sync"

	"github.com/timofey/newsroom/internal/application/editorial"
	"github.com/timofey/newsroom/internal/application/ingest"
	"github.com/timofey/newsroom/internal/application/messages"
	"github.com/timofey/newsroom/internal/infrastructure/postgres"
	"github.com/timofey/newsroom/internal/platform"
)

func main() {
	const name = "source-registry"
	platform.Run(name, func(ctx context.Context, rt *platform.Runtime) error {
		sources := postgres.NewSourceRepository(rt.Pool)
		uc := ingest.NewDiscoverSourceUseCase(sources, rt.Outbox())

		var wg sync.WaitGroup
		platform.StartOutboxRelay(ctx, rt, &wg)

		err := rt.Consumer.Subscribe(editorial.SubjectSourceDiscovered, "source-registry", func(cctx context.Context, data []byte) error {
			var msg messages.SourceDiscovered
			if err := json.Unmarshal(data, &msg); err != nil {
				return err
			}
			key := "discover:" + strconv.FormatInt(msg.TelegramChannelID, 10)
			return rt.Idempotency.Run(cctx, name, key, func(inner context.Context) error {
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
