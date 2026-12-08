package editorial

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/timofey/newsroom/internal/application/ports"
)

type OutboxWriter struct {
	outbox ports.OutboxRepository
}

func NewOutboxWriter(outbox ports.OutboxRepository) *OutboxWriter {
	return &OutboxWriter{outbox: outbox}
}

func (w *OutboxWriter) Enqueue(ctx context.Context, aggregateType string, aggregateID uuid.UUID, subject string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return w.outbox.Insert(ctx, ports.OutboxEvent{
		ID:            uuid.New(),
		AggregateType: aggregateType,
		AggregateID:   aggregateID,
		EventType:     subject,
		Payload:       raw,
		CreatedAt:     time.Now().UTC(),
	})
}
