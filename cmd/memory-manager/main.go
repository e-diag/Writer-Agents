package main

import (
	"context"
	"encoding/json"

	appanalytics "github.com/timofey/newsroom/internal/application/analytics"
	"github.com/timofey/newsroom/internal/application/editorial"
	"github.com/timofey/newsroom/internal/application/messages"
	"github.com/timofey/newsroom/internal/infrastructure/openrouter"
	"github.com/timofey/newsroom/internal/infrastructure/postgres"
	"github.com/timofey/newsroom/internal/platform"
)

func main() {
	const name = "memory-manager"
	platform.Run(name, func(ctx context.Context, rt *platform.Runtime) error {
		ai := openrouter.NewClient(rt.Config)
		memory := postgres.NewChannelMemoryRepository(rt.Pool)
		uc := appanalytics.NewMemoryUpdateUseCase(memory, ai)

		err := rt.Consumer.Subscribe(editorial.SubjectAnalyticsSnapshotCreated, "memory-manager", func(cctx context.Context, data []byte) error {
			var msg messages.AnalyticsSnapshotCreated
			if err := json.Unmarshal(data, &msg); err != nil {
				return err
			}
			return rt.Idempotency.Run(cctx, name, msg.SnapshotID.String(), func(inner context.Context) error {
				return uc.Handle(inner, msg)
			})
		})
		if err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	})
}
