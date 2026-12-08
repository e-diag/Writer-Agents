package editorial

import (
	"context"
	"fmt"

	"github.com/timofey/newsroom/internal/application/messages"
	"github.com/timofey/newsroom/internal/application/ports"
)

type ResolveSourceUseCase struct {
	sources ports.SourceRepository
}

func NewResolveSourceUseCase(sources ports.SourceRepository) *ResolveSourceUseCase {
	return &ResolveSourceUseCase{sources: sources}
}

func (uc *ResolveSourceUseCase) Resolve(ctx context.Context, signal *messages.IngestSignal) error {
	src, err := uc.sources.GetByTelegramChannelID(ctx, signal.ExternalChannelID)
	if err != nil {
		return fmt.Errorf("source not registered for channel %d: run source-registry or assign manually", signal.ExternalChannelID)
	}
	signal.SourceID = src.ID
	return nil
}
