package platform

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/timofey/newsroom/internal/application/ports"
	"github.com/timofey/newsroom/internal/infrastructure/nats"
	"github.com/timofey/newsroom/internal/infrastructure/postgres"
	"github.com/timofey/newsroom/internal/infrastructure/redis"
	"github.com/timofey/newsroom/pkg/config"
	"github.com/timofey/newsroom/pkg/health"
	"github.com/timofey/newsroom/pkg/idempotency"
)

type Runtime struct {
	Config     *config.Config
	Log        *slog.Logger
	Pool       *pgxpool.Pool
	Redis      *redis.Client
	NATS       *nats.Client
	Publisher  ports.EventPublisher
	Consumer   ports.MessageConsumer
	Idempotency *idempotency.Service
	Health     *health.Server
	HTTPServer *http.Server

	closes []func()
}

func NewRuntime(ctx context.Context, serviceName string, cfg *config.Config, log *slog.Logger) (*Runtime, error) {
	pool, err := postgres.NewPool(ctx, cfg.PostgresDSN)
	if err != nil {
		return nil, err
	}

	redisClient, err := redis.NewClient(ctx, cfg.RedisURL)
	if err != nil {
		pool.Close()
		return nil, err
	}

	natsClient, err := nats.NewClient(ctx, cfg.NATSURL, cfg.NATSStream)
	if err != nil {
		redisClient.Close()
		pool.Close()
		return nil, err
	}

	healthSrv := health.NewServer()
	healthSrv.Register("postgres", func(c context.Context) error { return postgres.Ping(c, pool) })
	healthSrv.Register("redis", redisClient.Ping)
	healthSrv.Register("nats", natsClient.Ping)

	rt := &Runtime{
		Config:      cfg,
		Log:         log,
		Pool:        pool,
		Redis:       redisClient,
		NATS:        natsClient,
		Publisher:   nats.NewPublisher(natsClient),
		Consumer:    nats.NewConsumer(natsClient),
		Idempotency: idempotency.New(redis.NewIdempotencyStore(redisClient), cfg.IdempotencyTTL),
		Health:      healthSrv,
		closes: []func(){
			func() { natsClient.Close() },
			func() { redisClient.Close() },
			func() { pool.Close() },
		},
	}

	rt.HTTPServer = &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.HTTPPort),
		Handler:           healthSrv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	return rt, nil
}

func (rt *Runtime) Close() {
	for _, fn := range rt.closes {
		fn()
	}
}

func (rt *Runtime) RunHTTP(ctx context.Context, wg *sync.WaitGroup) {
	wg.Add(1)
	go func() {
		defer wg.Done()
		rt.Log.Info("http server starting", "port", rt.Config.HTTPPort)
		if err := rt.HTTPServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			rt.Log.Error("http server error", "error", err)
		}
		<-ctx.Done()
	}()
}

func (rt *Runtime) Shutdown(ctx context.Context) {
	rt.Health.SetLive(false)
	shutdownCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_ = rt.HTTPServer.Shutdown(shutdownCtx)
	rt.Close()
}

func (rt *Runtime) TransientText() ports.TransientTextStore {
	return redis.NewTransientTextStore(rt.Redis)
}

func (rt *Runtime) Outbox() ports.OutboxRepository {
	return postgres.NewOutboxRepository(rt.Pool)
}

func (rt *Runtime) Events() ports.EventRepository {
	return postgres.NewEventRepository(rt.Pool)
}
