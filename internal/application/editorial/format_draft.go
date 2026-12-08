package editorial

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/timofey/newsroom/internal/application/messages"
	"github.com/timofey/newsroom/internal/application/ports"
	"github.com/timofey/newsroom/internal/domain/draft"
	"github.com/timofey/newsroom/internal/domain/event"
	"github.com/timofey/newsroom/pkg/telegramfmt"
)

type FormatDraftUseCase struct {
	events  ports.EventRepository
	drafts  ports.DraftRepository
	channels ports.ChannelRepository
	ai      ports.AIOrchestrator
	outbox  *OutboxWriter
	actor   string
}

func NewFormatDraftUseCase(
	events ports.EventRepository,
	drafts ports.DraftRepository,
	channels ports.ChannelRepository,
	ai ports.AIOrchestrator,
	outbox ports.OutboxRepository,
	actor string,
) *FormatDraftUseCase {
	return &FormatDraftUseCase{
		events:   events,
		drafts:   drafts,
		channels: channels,
		ai:       ai,
		outbox:   NewOutboxWriter(outbox),
		actor:    actor,
	}
}

func (uc *FormatDraftUseCase) Handle(ctx context.Context, payload messages.EventPayload) error {
	e, err := uc.events.GetByID(ctx, payload.EventID)
	if err != nil {
		return err
	}

	channels, err := uc.channels.ListActive(ctx)
	if err != nil {
		return err
	}

	for _, ch := range channels {
		key := fmt.Sprintf("edited_%s", ch.ID.String())
		rawEdited, ok := e.Metadata[key]
		if !ok {
			continue
		}
		editedMap, ok := rawEdited.(map[string]any)
		if !ok {
			continue
		}

		headline, _ := editedMap["headline"].(string)
		body, _ := editedMap["body"].(string)

		formatted, err := uc.ai.CompleteJSON(ctx, ports.AIRequest{
			Profile: ports.AgentFormatter,
			SystemPrompt: `Format news for Telegram using HTML. Use blockquotes, lists, bold, links when appropriate.`,
			UserPrompt: fmt.Sprintf("Headline: %s\nBody: %s\nPremiumEmoji: %v\nTables: %v\nBlockquote: %v",
				headline, body, ch.Features.PremiumEmoji, ch.Features.Tables, ch.Features.ExpandableBlockquote),
			JSONSchemaHint: `{"content":string,"parse_mode":string}`,
		})
		if err != nil {
			return err
		}

		var fmtResult struct {
			Content   string `json:"content"`
			ParseMode string `json:"parse_mode"`
		}
		if err := json.Unmarshal([]byte(formatted), &fmtResult); err != nil {
			return err
		}
		if fmtResult.ParseMode == "" {
			fmtResult.ParseMode = "HTML"
		}

		content := telegramfmt.ValidateAndTrim(fmtResult.Content, fmtResult.ParseMode)
		d := draft.New(e.ID, ch.ID, draft.Content{
			Text:      content,
			ParseMode: fmtResult.ParseMode,
		})
		if err := uc.drafts.Create(ctx, d); err != nil {
			return err
		}

		if err := uc.outbox.Enqueue(ctx, "draft", d.ID, SubjectDraftReady, messages.DraftReady{
			DraftID:   d.ID,
			EventID:   e.ID,
			ChannelID: ch.ID,
		}); err != nil {
			return err
		}
	}

	_ = e.TransitionTo(event.EditorialReady, uc.actor)
	return uc.events.Update(ctx, e)
}
