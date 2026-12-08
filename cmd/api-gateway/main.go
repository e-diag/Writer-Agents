package main

import (
	"context"

	"github.com/timofey/newsroom/internal/infrastructure/httpapi"
	"github.com/timofey/newsroom/internal/infrastructure/postgres"
	"github.com/timofey/newsroom/internal/platform"
	"github.com/timofey/newsroom/pkg/telemetry"
)

func main() {
	const name = "api-gateway"
	platform.Run(name, func(ctx context.Context, rt *platform.Runtime) error {
		telemetry.Init(rt.Config.OTELExporterEndpoint, name)

		srv := httpapi.NewServer(
			postgres.NewChannelRepository(rt.Pool),
			postgres.NewSourceRepository(rt.Pool),
			postgres.NewDraftRepository(rt.Pool),
			postgres.NewAdminRepository(rt.Pool),
			postgres.NewEventRepository(rt.Pool),
		)

		rt.HTTPServer.Handler = srv.Router()
		rt.Log.Info("api gateway listening", "port", rt.Config.HTTPPort)
		<-ctx.Done()
		return ctx.Err()
	})
}
