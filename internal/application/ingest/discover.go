package ingest

import (
	"context"

	"github.com/timofey/newsroom/internal/application/editorial"
	"github.com/timofey/newsroom/internal/application/messages"
	"github.com/timofey/newsroom/internal/application/ports"
	"github.com/timofey/newsroom/internal/domain/source"
)

type DiscoverSourceUseCase struct {
	sources ports.SourceRepository
	outbox  *editorial.OutboxWriter
}

func NewDiscoverSourceUseCase(sources ports.SourceRepository, outbox ports.OutboxRepository) *DiscoverSourceUseCase {
	return &DiscoverSourceUseCase{
		sources: sources,
		outbox:  editorial.NewOutboxWriter(outbox),
	}
}

func (uc *DiscoverSourceUseCase) Handle(ctx context.Context, msg messages.SourceDiscovered) error {
	s := source.New(msg.TelegramChannelID, msg.Username, msg.Title)
	if err := uc.sources.Upsert(ctx, s); err != nil {
		return err
	}
	return uc.outbox.Enqueue(ctx, "source", s.ID, editorial.SubjectSourceDiscovered, map[string]any{
		"source_id":           s.ID,
		"telegram_channel_id": s.TelegramChannelID,
		"title":               s.Title,
	})
}
