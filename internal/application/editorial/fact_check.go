package editorial

import (
	"context"
	"encoding/json"
	"regexp"

	"github.com/timofey/newsroom/internal/application/messages"
	"github.com/timofey/newsroom/internal/application/ports"
	"github.com/timofey/newsroom/internal/domain/event"
)

var (
	adPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)промокод`),
		regexp.MustCompile(`(?i)скидк[аи]`),
		regexp.MustCompile(`(?i)реклам`),
		regexp.MustCompile(`(?i)партн[её]рск`),
		regexp.MustCompile(`(?i)referral|ref=`),
	}
)

type FactCheckUseCase struct {
	events ports.EventRepository
	text   ports.TransientTextStore
	ai     ports.AIOrchestrator
	outbox *OutboxWriter
	actor  string
}

func NewFactCheckUseCase(events ports.EventRepository, text ports.TransientTextStore, ai ports.AIOrchestrator, outbox ports.OutboxRepository, actor string) *FactCheckUseCase {
	return &FactCheckUseCase{
		events: events,
		text:   text,
		ai:     ai,
		outbox: NewOutboxWriter(outbox),
		actor:  actor,
	}
}

func (uc *FactCheckUseCase) Handle(ctx context.Context, payload messages.EventPayload) error {
	e, err := uc.events.GetByID(ctx, payload.EventID)
	if err != nil {
		return err
	}

	combined := e.Title + "\n" + e.Summary
	for _, s := range e.Sources {
		if t, _ := uc.text.Get(ctx, s.ContentHash); t != "" {
			combined += "\n" + t
		}
	}

	for _, p := range adPatterns {
		if p.MatchString(combined) {
			e.Reject("heuristic: advertisement pattern detected", uc.actor)
			return uc.events.Update(ctx, e)
		}
	}

	raw, err := uc.ai.CompleteJSON(ctx, ports.AIRequest{
		Profile:      ports.AgentFactChecker,
		SystemPrompt: `Verify news quality. Reject ads and clickbait. Only confirm facts present in sources.`,
		UserPrompt:   combined,
		JSONSchemaHint: `{"passed":bool,"confidence":number,"rejection_reason":string,"cleaned_facts":[string],"is_clickbait":bool,"is_advertisement":bool}`,
		Temperature: 0.1,
	})
	if err != nil {
		return err
	}

	var result struct {
		Passed          bool     `json:"passed"`
		Confidence      float64  `json:"confidence"`
		RejectionReason string   `json:"rejection_reason"`
		CleanedFacts    []string `json:"cleaned_facts"`
		IsClickbait     bool     `json:"is_clickbait"`
		IsAdvertisement bool     `json:"is_advertisement"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return err
	}

	if !result.Passed || result.IsAdvertisement || result.IsClickbait {
		reason := result.RejectionReason
		if reason == "" {
			reason = "failed fact check"
		}
		e.Reject(reason, uc.actor)
		return uc.events.Update(ctx, e)
	}

	e.Confidence = result.Confidence
	if len(result.CleanedFacts) > 0 {
		e.Metadata["cleaned_facts"] = result.CleanedFacts
	}
	_ = e.TransitionTo(event.EditorialEditing, uc.actor)
	if err := uc.events.Update(ctx, e); err != nil {
		return err
	}

	return uc.outbox.Enqueue(ctx, "event", e.ID, SubjectEventVerified, messages.EventPayload{
		EventID:        e.ID,
		EditorialState: string(e.EditorialState),
		Action:         "verified",
	})
}
