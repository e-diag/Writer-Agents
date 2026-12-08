package editorial

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/timofey/newsroom/internal/application/messages"
	"github.com/timofey/newsroom/internal/application/ports"
	"github.com/timofey/newsroom/pkg/config"
)

type DetectDuplicateUseCase struct {
	events   ports.EventRepository
	text     ports.TransientTextStore
	ai       ports.AIOrchestrator
	outbox   *OutboxWriter
	cfg      *config.Config
	actor    string
}

func NewDetectDuplicateUseCase(
	events ports.EventRepository,
	text ports.TransientTextStore,
	ai ports.AIOrchestrator,
	outbox ports.OutboxRepository,
	cfg *config.Config,
	actor string,
) *DetectDuplicateUseCase {
	return &DetectDuplicateUseCase{
		events: events,
		text:   text,
		ai:     ai,
		outbox: NewOutboxWriter(outbox),
		cfg:    cfg,
		actor:  actor,
	}
}

func (uc *DetectDuplicateUseCase) Handle(ctx context.Context, signal messages.IngestSignal) error {
	if err := uc.text.Store(ctx, signal.ContentHash, signal.Text, uc.cfg.TransientTextTTL); err != nil {
		return fmt.Errorf("store transient text: %w", err)
	}

	embedding, err := uc.ai.Embed(ctx, signal.Title+"\n"+signal.Text)
	if err != nil {
		return fmt.Errorf("embed: %w", err)
	}

	candidates, err := uc.events.SearchSimilar(ctx, embedding, 5, uc.cfg.DedupCosineThreshold)
	if err != nil {
		return fmt.Errorf("search similar: %w", err)
	}

	msg := DuplicateResolvedMessage{
		IdempotencyKey: signal.IdempotencyKey,
		Action:         DuplicateActionCreate,
		Title:          signal.Title,
		Summary:        truncate(signal.Text, 500),
		Source: SourcePayload{
			SourceID:          signal.SourceID,
			TelegramMessageID: signal.ExternalMessageID,
			ContentHash:       signal.ContentHash,
			Excerpt:           truncate(signal.Text, 500),
			Reliability:       0.7,
			FetchedAt:         signal.ReceivedAt,
		},
	}

	if len(candidates) > 0 {
		same, attachID, title, err := uc.verifyDuplicate(ctx, signal, candidates)
		if err != nil {
			return err
		}
		if same {
			msg.Action = DuplicateActionAttach
			msg.EventID = &attachID
			if title != "" {
				msg.Title = title
			}
		} else if candidates[0].Similarity >= uc.cfg.DedupCosineHighThreshold {
			msg.Action = DuplicateActionAttach
			msg.EventID = &candidates[0].Event.ID
		}
	}

	return uc.outbox.Enqueue(ctx, "signal", signal.SourceID, SubjectDuplicateResolved, msg)
}

func (uc *DetectDuplicateUseCase) verifyDuplicate(ctx context.Context, signal messages.IngestSignal, candidates []ports.SimilarEvent) (bool, uuid.UUID, string, error) {
	var sb strings.Builder
	for i, c := range candidates {
		sb.WriteString(fmt.Sprintf("Candidate %d (similarity %.2f): %s — %s\n", i+1, c.Similarity, c.Event.Title, c.Event.Summary))
	}

	prompt := fmt.Sprintf("New item:\nTitle: %s\nText: %s\n\nCandidates:\n%s", signal.Title, truncate(signal.Text, 1000), sb.String())
	raw, err := uc.ai.CompleteJSON(ctx, ports.AIRequest{
		Profile: ports.AgentDuplicate,
		SystemPrompt: `You detect if news items describe the same real-world event. Compare semantic meaning, not wording.`,
		UserPrompt:   prompt,
		JSONSchemaHint: `{"same_event":bool,"confidence":number,"reason":string,"suggested_title":string,"match_index":number}`,
		Temperature: 0.1,
	})
	if err != nil {
		return false, uuid.Nil, "", err
	}

	var result struct {
		SameEvent      bool    `json:"same_event"`
		SuggestedTitle string  `json:"suggested_title"`
		MatchIndex     float64 `json:"match_index"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return false, uuid.Nil, "", err
	}
	if !result.SameEvent || len(candidates) == 0 {
		return false, uuid.Nil, "", nil
	}
	idx := int(result.MatchIndex) - 1
	if idx < 0 || idx >= len(candidates) {
		idx = 0
	}
	return true, candidates[idx].Event.ID, result.SuggestedTitle, nil
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
