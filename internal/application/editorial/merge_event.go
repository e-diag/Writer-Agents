package editorial

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/timofey/newsroom/internal/application/messages"
	"github.com/timofey/newsroom/internal/application/ports"
	"github.com/timofey/newsroom/internal/domain/event"
)

type MergeEventUseCase struct {
	events ports.EventRepository
	text   ports.TransientTextStore
	ai     ports.AIOrchestrator
	outbox *OutboxWriter
	actor  string
}

func NewMergeEventUseCase(events ports.EventRepository, text ports.TransientTextStore, ai ports.AIOrchestrator, outbox ports.OutboxRepository, actor string) *MergeEventUseCase {
	return &MergeEventUseCase{
		events: events,
		text:   text,
		ai:     ai,
		outbox: NewOutboxWriter(outbox),
		actor:  actor,
	}
}

func (uc *MergeEventUseCase) Handle(ctx context.Context, payload messages.EventPayload) error {
	e, err := uc.events.GetByID(ctx, payload.EventID)
	if err != nil {
		return err
	}

	if len(e.Sources) < 2 {
		_ = e.TransitionTo(event.EditorialMerging, uc.actor)
		_ = e.TransitionTo(event.EditorialFactChecking, uc.actor)
		return uc.enqueueMerged(ctx, e)
	}

	var excerpts []string
	for _, s := range e.Sources {
		text, _ := uc.text.Get(ctx, s.ContentHash)
		if text == "" {
			text = s.Excerpt
		}
		excerpts = append(excerpts, fmt.Sprintf("[reliability %.2f] %s", s.Reliability, text))
	}

	raw, err := uc.ai.CompleteJSON(ctx, ports.AIRequest{
		Profile:      ports.AgentMerge,
		SystemPrompt: `Merge multiple news sources into unified title, summary and confirmed facts. Never invent information.`,
		UserPrompt:   strings.Join(excerpts, "\n---\n"),
		JSONSchemaHint: `{"title":string,"summary":string,"facts":[string],"conflicting_claims":[string]}`,
	})
	if err != nil {
		return err
	}

	var merged struct {
		Title              string   `json:"title"`
		Summary            string   `json:"summary"`
		Facts              []string `json:"facts"`
		ConflictingClaims  []string `json:"conflicting_claims"`
	}
	if err := json.Unmarshal([]byte(raw), &merged); err != nil {
		return err
	}

	if merged.Title != "" {
		e.Title = merged.Title
	}
	if merged.Summary != "" {
		e.Summary = merged.Summary
	}
	if len(merged.Facts) > 0 {
		e.Metadata["merged_facts"] = merged.Facts
	}
	if len(merged.ConflictingClaims) > 0 {
		e.Metadata["conflicting_claims"] = merged.ConflictingClaims
	}

	_ = e.TransitionTo(event.EditorialMerging, uc.actor)
	_ = e.TransitionTo(event.EditorialFactChecking, uc.actor)
	if err := uc.events.Update(ctx, e); err != nil {
		return err
	}
	return uc.enqueueMerged(ctx, e)
}

func (uc *MergeEventUseCase) enqueueMerged(ctx context.Context, e *event.Event) error {
	return uc.outbox.Enqueue(ctx, "event", e.ID, SubjectEventMerged, messages.EventPayload{
		EventID:        e.ID,
		EditorialState: string(e.EditorialState),
		Action:         "merged",
	})
}
