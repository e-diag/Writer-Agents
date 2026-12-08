package channel

import (
	"time"

	"github.com/google/uuid"
)

type MemoryEntry struct {
	PublicationID uuid.UUID `json:"publication_id"`
	Pattern       string    `json:"pattern"`
	Score         float64   `json:"score"`
	RecordedAt    time.Time `json:"recorded_at"`
}

type Memory struct {
	ID               uuid.UUID
	ChannelID        uuid.UUID
	BestPublications []MemoryEntry
	FailedPatterns   []MemoryEntry
	StyleHints       []string
	PreferredWords   []string
	AvoidWords       []string
	AdminPreferences map[string]string
	UpdatedAt        time.Time
}

func NewMemory(channelID uuid.UUID) *Memory {
	return &Memory{
		ID:               uuid.New(),
		ChannelID:        channelID,
		BestPublications: []MemoryEntry{},
		FailedPatterns:   []MemoryEntry{},
		StyleHints:       []string{},
		PreferredWords:   []string{},
		AvoidWords:       []string{},
		AdminPreferences: map[string]string{},
		UpdatedAt:        time.Now().UTC(),
	}
}
