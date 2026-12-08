package idempotency

import (
	"context"
	"fmt"
	"time"

	"github.com/timofey/newsroom/internal/application/ports"
)

type Service struct {
	store ports.IdempotencyStore
	ttl   time.Duration
}

func New(store ports.IdempotencyStore, ttl time.Duration) *Service {
	return &Service{store: store, ttl: ttl}
}

func (s *Service) Run(ctx context.Context, serviceName, key string, fn func(ctx context.Context) error) error {
	exists, err := s.store.Exists(ctx, serviceName, key)
	if err != nil {
		return fmt.Errorf("idempotency check: %w", err)
	}
	if exists {
		return nil
	}

	if err := fn(ctx); err != nil {
		return err
	}

	if err := s.store.Set(ctx, serviceName, key, s.ttl); err != nil {
		return fmt.Errorf("idempotency set: %w", err)
	}
	return nil
}
