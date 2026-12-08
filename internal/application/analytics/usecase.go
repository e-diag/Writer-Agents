package analytics

import (
	"context"
	"encoding/json"

	"github.com/timofey/newsroom/internal/application/editorial"
	"github.com/timofey/newsroom/internal/application/messages"
	"github.com/timofey/newsroom/internal/application/ports"
	domain "github.com/timofey/newsroom/internal/domain/analytics"
)

type CollectUseCase struct {
	analytics    ports.AnalyticsRepository
	publications ports.PublicationRepository
	outbox       *editorial.OutboxWriter
}

func NewCollectUseCase(analytics ports.AnalyticsRepository, publications ports.PublicationRepository, outbox ports.OutboxRepository) *CollectUseCase {
	return &CollectUseCase{
		analytics:    analytics,
		publications: publications,
		outbox:       editorial.NewOutboxWriter(outbox),
	}
}

type StatsProvider interface {
	GetMessageStats(ctx context.Context, channelID, messageID int64) (views, forwards int, reactions map[string]int, err error)
}

func (uc *CollectUseCase) Handle(ctx context.Context, msg messages.PublicationCompleted, stats StatsProvider) error {
	snap := domain.New(msg.PublicationID)
	if stats != nil && msg.TelegramMessageID > 0 {
		views, forwards, reactions, err := stats.GetMessageStats(ctx, 0, msg.TelegramMessageID)
		if err == nil {
			snap.Views = views
			snap.Forwards = forwards
			snap.ReactionsByType = reactions
			for _, c := range reactions {
				snap.ReactionsTotal += c
			}
		}
	}

	if err := uc.analytics.Create(ctx, snap); err != nil {
		return err
	}

	return uc.outbox.Enqueue(ctx, "analytics", snap.ID, editorial.SubjectAnalyticsSnapshotCreated, messages.AnalyticsSnapshotCreated{
		SnapshotID:    snap.ID,
		PublicationID: msg.PublicationID,
		ChannelID:     msg.ChannelID,
		Views:         snap.Views,
	})
}

type MemoryUpdateUseCase struct {
	memory ports.ChannelMemoryRepository
	ai     ports.AIOrchestrator
}

func NewMemoryUpdateUseCase(memory ports.ChannelMemoryRepository, ai ports.AIOrchestrator) *MemoryUpdateUseCase {
	return &MemoryUpdateUseCase{memory: memory, ai: ai}
}

func (uc *MemoryUpdateUseCase) Handle(ctx context.Context, msg messages.AnalyticsSnapshotCreated) error {
	mem, err := uc.memory.GetByChannelID(ctx, msg.ChannelID)
	if err != nil {
		return err
	}

	raw, err := uc.ai.CompleteJSON(ctx, ports.AIRequest{
		Profile:      ports.AgentMemory,
		SystemPrompt: `Analyze publication performance and suggest style hints, preferred words, and patterns to avoid.`,
		UserPrompt:   marshalStats(msg),
		JSONSchemaHint: `{"style_hints":[string],"preferred_words":[string],"avoid_words":[string],"pattern":string,"score":number}`,
	})
	if err != nil {
		return err
	}

	var result struct {
		StyleHints     []string `json:"style_hints"`
		PreferredWords []string `json:"preferred_words"`
		AvoidWords     []string `json:"avoid_words"`
		Pattern        string   `json:"pattern"`
		Score          float64  `json:"score"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return err
	}

	if len(result.StyleHints) > 0 {
		mem.StyleHints = appendUnique(mem.StyleHints, result.StyleHints, 20)
	}
	if len(result.PreferredWords) > 0 {
		mem.PreferredWords = appendUnique(mem.PreferredWords, result.PreferredWords, 50)
	}
	if len(result.AvoidWords) > 0 {
		mem.AvoidWords = appendUnique(mem.AvoidWords, result.AvoidWords, 50)
	}

	return uc.memory.Upsert(ctx, mem)
}

func marshalStats(msg messages.AnalyticsSnapshotCreated) string {
	b, _ := json.Marshal(msg)
	return string(b)
}

func appendUnique(base, add []string, max int) []string {
	seen := map[string]struct{}{}
	for _, s := range base {
		seen[s] = struct{}{}
	}
	for _, s := range add {
		if _, ok := seen[s]; !ok {
			base = append(base, s)
			seen[s] = struct{}{}
		}
	}
	if len(base) > max {
		base = base[len(base)-max:]
	}
	return base
}
