package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"sync"

	"github.com/timofey/newsroom/internal/application/editorial"
	"github.com/timofey/newsroom/pkg/config"
	"github.com/timofey/newsroom/pkg/logger"
	"github.com/timofey/newsroom/pkg/shutdown"
)

func Run(serviceName string, run func(ctx context.Context, rt *Runtime) error) {
	os.Setenv("SERVICE_NAME", serviceName)
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "config: %v\n", err)
		os.Exit(1)
	}
	log := logger.New(serviceName, cfg.LogLevel, cfg.LogFormat)
	ctx, cancel := shutdown.Context(log)
	defer cancel()

	rt, err := NewRuntime(ctx, serviceName, cfg, log)
	if err != nil {
		log.Error("runtime init failed", "error", err)
		os.Exit(1)
	}

	var wg sync.WaitGroup
	rt.RunHTTP(ctx, &wg)

	if err := run(ctx, rt); err != nil && err != context.Canceled {
		log.Error("service failed", "error", err)
		rt.Shutdown(context.Background())
		os.Exit(1)
	}

	<-ctx.Done()
	log.Info("shutting down")
	rt.Shutdown(context.Background())
	wg.Wait()
}

func StartOutboxRelay(ctx context.Context, rt *Runtime, wg *sync.WaitGroup) {
	relay := editorial.NewOutboxRelay(rt.Outbox(), rt.Publisher, rt.Log)
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = relay.Run(ctx)
	}()
}

func SubscribeJSON[T any](rt *Runtime, serviceName, subject, durable string, handler func(ctx context.Context, msg T) error) error {
	return rt.Consumer.Subscribe(subject, durable, func(ctx context.Context, data []byte) error {
		var msg T
		if err := json.Unmarshal(data, &msg); err != nil {
			return fmt.Errorf("unmarshal: %w", err)
		}
		return rt.Idempotency.Run(ctx, serviceName, durable+":"+string(data), func(c context.Context) error {
			return handler(c, msg)
		})
	})
}

func SubscribeJSONKeyed[T any](rt *Runtime, serviceName, subject, durable string, keyField func(T) string, handler func(ctx context.Context, msg T) error) error {
	return rt.Consumer.Subscribe(subject, durable, func(ctx context.Context, data []byte) error {
		var msg T
		if err := json.Unmarshal(data, &msg); err != nil {
			return fmt.Errorf("unmarshal: %w", err)
		}
		key := keyField(msg)
		return rt.Idempotency.Run(ctx, serviceName, key, func(c context.Context) error {
			return handler(c, msg)
		})
	})
}

func LogSubscribe(log *slog.Logger, subject string) {
	log.Info("subscribed", "subject", subject)
}
