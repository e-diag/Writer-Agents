package editorial

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/timofey/newsroom/internal/application/ports"
	"github.com/timofey/newsroom/internal/domain/event"
)

type DuplicateAction string

const (
	DuplicateActionCreate DuplicateAction = "create"
	DuplicateActionAttach DuplicateAction = "attach"
)

type DuplicateResolvedMessage struct {
	IdempotencyKey string          `json:"idempotency_key"`
	Action         DuplicateAction `json:"action"`
	EventID        *uuid.UUID      `json:"event_id,omitempty"`
	Title          string          `json:"title"`
	Summary        string          `json:"summary"`
	Source         SourcePayload   `json:"source"`
}

type SourcePayload struct {
	SourceID          uuid.UUID `json:"source_id"`
	TelegramMessageID int64     `json:"telegram_message_id"`
	ContentHash       string    `json:"content_hash"`
	Excerpt           string    `json:"excerpt"`
	Reliability       float64   `json:"reliability"`
	FetchedAt         time.Time `json:"fetched_at"`
}

type EventUpdatedMessage struct {
	EventID        uuid.UUID `json:"event_id"`
	EditorialState string    `json:"editorial_state"`
	Action         string    `json:"action"`
}

type ManageEventUseCase struct {
	events ports.EventRepository
	outbox ports.OutboxRepository
	actor  string
}

func NewManageEventUseCase(events ports.EventRepository, outbox ports.OutboxRepository, actor string) *ManageEventUseCase {
	return &ManageEventUseCase{events: events, outbox: outbox, actor: actor}
}

func (uc *ManageEventUseCase) HandleDuplicateResolved(ctx context.Context, msg DuplicateResolvedMessage) error {
	source := event.SourceReference{
		SourceID:          msg.Source.SourceID,
		TelegramMessageID: msg.Source.TelegramMessageID,
		ContentHash:       msg.Source.ContentHash,
		Excerpt:           msg.Source.Excerpt,
		Reliability:       msg.Source.Reliability,
		FetchedAt:         msg.Source.FetchedAt,
	}

	var (
		resultEvent *event.Event
		action      string
		err         error
	)

	switch msg.Action {
	case DuplicateActionAttach:
		if msg.EventID == nil {
			return fmt.Errorf("attach action requires event_id")
		}
		resultEvent, err = uc.events.GetByID(ctx, *msg.EventID)
		if err != nil {
			return err
		}
		if err := resultEvent.AttachSource(source, uc.actor); err != nil {
			return err
		}
		if err := uc.events.AttachSource(ctx, resultEvent, source); err != nil {
			return err
		}
		action = "attached"
	case DuplicateActionCreate:
		resultEvent, err = event.New(msg.Title, msg.Summary, source, uc.actor)
		if err != nil {
			return err
		}
		if err := uc.events.Create(ctx, resultEvent); err != nil {
			return err
		}
		action = "created"
	default:
		return fmt.Errorf("unknown duplicate action: %s", msg.Action)
	}

	return uc.enqueueEventUpdated(ctx, resultEvent, action)
}

func (uc *ManageEventUseCase) enqueueEventUpdated(ctx context.Context, e *event.Event, action string) error {
	payload, err := json.Marshal(EventUpdatedMessage{
		EventID:        e.ID,
		EditorialState: string(e.EditorialState),
		Action:         action,
	})
	if err != nil {
		return fmt.Errorf("marshal event updated: %w", err)
	}

	return uc.outbox.Insert(ctx, ports.OutboxEvent{
		ID:            uuid.New(),
		AggregateType: "event",
		AggregateID:   e.ID,
		EventType:     SubjectEventUpdated,
		Payload:       payload,
		CreatedAt:     time.Now().UTC(),
	})
}
