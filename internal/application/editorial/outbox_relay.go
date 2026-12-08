package editorial

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/timofey/newsroom/internal/application/ports"
)

type OutboxRelay struct {
	outbox    ports.OutboxRepository
	publisher ports.EventPublisher
	log       *slog.Logger
	batchSize int
	interval  time.Duration
}

func NewOutboxRelay(outbox ports.OutboxRepository, publisher ports.EventPublisher, log *slog.Logger) *OutboxRelay {
	return &OutboxRelay{
		outbox:    outbox,
		publisher: publisher,
		log:       log,
		batchSize: 100,
		interval:  200 * time.Millisecond,
	}
}

func (r *OutboxRelay) Run(ctx context.Context) error {
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := r.processBatch(ctx); err != nil {
				r.log.Error("outbox relay batch failed", "error", err)
			}
		}
	}
}

func (r *OutboxRelay) processBatch(ctx context.Context) error {
	events, err := r.outbox.FetchUnpublished(ctx, r.batchSize)
	if err != nil {
		return err
	}
	if len(events) == 0 {
		return nil
	}

	var publishedIDs []uuid.UUID
	for _, evt := range events {
		if err := r.publisher.Publish(ctx, evt.EventType, evt.Payload); err != nil {
			r.log.Error("publish outbox event failed",
				"event_id", evt.ID,
				"subject", evt.EventType,
				"error", err,
			)
			continue
		}
		publishedIDs = append(publishedIDs, evt.ID)
	}

	if len(publishedIDs) == 0 {
		return fmt.Errorf("failed to publish any of %d outbox events", len(events))
	}

	return r.outbox.MarkPublished(ctx, publishedIDs)
}
