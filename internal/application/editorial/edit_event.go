package editorial

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/timofey/newsroom/internal/application/messages"
	"github.com/timofey/newsroom/internal/application/ports"
	"github.com/timofey/newsroom/internal/domain/channel"
	"github.com/timofey/newsroom/internal/domain/event"
)

type EditEventUseCase struct {
	events   ports.EventRepository
	channels ports.ChannelRepository
	memory   ports.ChannelMemoryRepository
	ai       ports.AIOrchestrator
	outbox   *OutboxWriter
	actor    string
}

func NewEditEventUseCase(
	events ports.EventRepository,
	channels ports.ChannelRepository,
	memory ports.ChannelMemoryRepository,
	ai ports.AIOrchestrator,
	outbox ports.OutboxRepository,
	actor string,
) *EditEventUseCase {
	return &EditEventUseCase{
		events:   events,
		channels: channels,
		memory:   memory,
		ai:       ai,
		outbox:   NewOutboxWriter(outbox),
		actor:    actor,
	}
}

func (uc *EditEventUseCase) Handle(ctx context.Context, payload messages.EventPayload) error {
	e, err := uc.events.GetByID(ctx, payload.EventID)
	if err != nil {
		return err
	}

	channels, err := uc.channels.ListActive(ctx)
	if err != nil {
		return err
	}

	factStr := factsFromMetadata(e)
	if factStr == "" {
		factStr = e.Summary
	}

	for _, ch := range channels {
		if e.Importance < ch.MinImportance {
			continue
		}
		if !channelMatchesEvent(ch, e) {
			continue
		}

		mem, _ := uc.memory.GetByChannelID(ctx, ch.ID)
		prompt := fmt.Sprintf("Event: %s\nFacts: %s\nStyle: %s\nTone: %s\nLength: %s\nHints: %v",
			e.Title, factStr, ch.Style, ch.Tone, ch.TargetLength, mem.StyleHints)

		raw, err := uc.ai.CompleteJSON(ctx, ports.AIRequest{
			Profile: ports.AgentEditor,
			SystemPrompt: `Write an original news post. Do NOT rewrite source text. Use only confirmed facts. Never invent information.`,
			UserPrompt:   prompt,
			JSONSchemaHint: `{"headline":string,"body":string,"key_points":[string]}`,
			Temperature: 0.7,
		})
		if err != nil {
			return err
		}

		var edited struct {
			Headline  string   `json:"headline"`
			Body      string   `json:"body"`
			KeyPoints []string `json:"key_points"`
		}
		if err := json.Unmarshal([]byte(raw), &edited); err != nil {
			return err
		}

		e.Metadata[fmt.Sprintf("edited_%s", ch.ID.String())] = map[string]any{
			"headline":   edited.Headline,
			"body":       edited.Body,
			"key_points": edited.KeyPoints,
			"channel_id": ch.ID.String(),
		}
	}

	_ = e.TransitionTo(event.EditorialFormatting, uc.actor)
	if err := uc.events.Update(ctx, e); err != nil {
		return err
	}

	return uc.outbox.Enqueue(ctx, "event", e.ID, SubjectEventEdited, messages.EventPayload{
		EventID:        e.ID,
		EditorialState: string(e.EditorialState),
		Action:         "edited",
	})
}

func channelMatchesEvent(ch *channel.Channel, e *event.Event) bool {
	if len(ch.SourceIDs) == 0 {
		return true
	}
	for _, src := range e.Sources {
		for _, chSrc := range ch.SourceIDs {
			if src.SourceID == chSrc {
				return true
			}
		}
	}
	return false
}

func factsFromMetadata(e *event.Event) string {
	raw, ok := e.Metadata["cleaned_facts"]
	if !ok {
		return ""
	}
	switch v := raw.(type) {
	case []any:
		var parts []string
		for _, item := range v {
			if s, ok := item.(string); ok {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "; ")
	case []string:
		return strings.Join(v, "; ")
	default:
		return ""
	}
}
