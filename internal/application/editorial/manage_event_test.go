package editorial_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/timofey/newsroom/internal/application/editorial"
	"github.com/timofey/newsroom/internal/application/ports"
	"github.com/timofey/newsroom/internal/domain/event"
)

type memoryEventRepo struct {
	events map[uuid.UUID]*event.Event
}

func newMemoryEventRepo() *memoryEventRepo {
	return &memoryEventRepo{events: make(map[uuid.UUID]*event.Event)}
}

func (r *memoryEventRepo) Create(_ context.Context, e *event.Event) error {
	r.events[e.ID] = e
	return nil
}

func (r *memoryEventRepo) Update(_ context.Context, e *event.Event) error {
	r.events[e.ID] = e
	return nil
}

func (r *memoryEventRepo) GetByID(_ context.Context, id uuid.UUID) (*event.Event, error) {
	e, ok := r.events[id]
	if !ok {
		return nil, assert.AnError
	}
	return e, nil
}

func (r *memoryEventRepo) AttachSource(_ context.Context, e *event.Event, _ event.SourceReference) error {
	r.events[e.ID] = e
	return nil
}

func (r *memoryEventRepo) SearchSimilar(context.Context, []float32, int, float64) ([]ports.SimilarEvent, error) {
	return nil, nil
}

func (r *memoryEventRepo) ListByEditorialState(context.Context, event.EditorialState, int) ([]*event.Event, error) {
	return nil, nil
}

type memoryOutbox struct {
	events []ports.OutboxEvent
}

func (o *memoryOutbox) Insert(_ context.Context, evt ports.OutboxEvent) error {
	o.events = append(o.events, evt)
	return nil
}

func (o *memoryOutbox) FetchUnpublished(context.Context, int) ([]ports.OutboxEvent, error) {
	return o.events, nil
}

func (o *memoryOutbox) MarkPublished(context.Context, []uuid.UUID) error { return nil }

func TestHandleDuplicateResolvedCreate(t *testing.T) {
	repo := newMemoryEventRepo()
	outbox := &memoryOutbox{}
	uc := editorial.NewManageEventUseCase(repo, outbox, "test")

	sourceID := uuid.New()
	err := uc.HandleDuplicateResolved(context.Background(), editorial.DuplicateResolvedMessage{
		IdempotencyKey: "test-key",
		Action:         editorial.DuplicateActionCreate,
		Title:          "OpenAI GPT-6",
		Summary:        "New model release",
		Source: editorial.SourcePayload{
			SourceID:          sourceID,
			TelegramMessageID: 100,
			ContentHash:       "hash",
			Excerpt:           "GPT-6 announced",
			Reliability:       0.9,
			FetchedAt:         time.Now().UTC(),
		},
	})
	require.NoError(t, err)
	assert.Len(t, repo.events, 1)
	assert.Len(t, outbox.events, 1)
	assert.Equal(t, editorial.SubjectEventUpdated, outbox.events[0].EventType)
}

func TestHandleDuplicateResolvedAttach(t *testing.T) {
	repo := newMemoryEventRepo()
	outbox := &memoryOutbox{}
	uc := editorial.NewManageEventUseCase(repo, outbox, "test")

	sourceID := uuid.New()
	existing, err := event.New("Title", "Summary", event.SourceReference{
		SourceID:  sourceID,
		FetchedAt: time.Now().UTC(),
	}, "test")
	require.NoError(t, err)
	repo.events[existing.ID] = existing

	newSourceID := uuid.New()
	err = uc.HandleDuplicateResolved(context.Background(), editorial.DuplicateResolvedMessage{
		IdempotencyKey: "attach-key",
		Action:         editorial.DuplicateActionAttach,
		EventID:        &existing.ID,
		Source: editorial.SourcePayload{
			SourceID:          newSourceID,
			TelegramMessageID: 200,
			FetchedAt:         time.Now().UTC(),
		},
	})
	require.NoError(t, err)
	assert.Len(t, existing.Sources, 2)
}
