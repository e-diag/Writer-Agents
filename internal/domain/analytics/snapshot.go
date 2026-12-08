package analytics

import (
	"time"

	"github.com/google/uuid"
)

type Snapshot struct {
	ID              uuid.UUID
	PublicationID   uuid.UUID
	Views           int
	ReactionsTotal  int
	ReactionsByType map[string]int
	Forwards        int
	Comments        int
	SubscriberDelta int
	ButtonClicks    map[string]int
	CollectedAt     time.Time
}

func New(publicationID uuid.UUID) *Snapshot {
	return &Snapshot{
		ID:              uuid.New(),
		PublicationID:   publicationID,
		ReactionsByType: map[string]int{},
		ButtonClicks:    map[string]int{},
		CollectedAt:     time.Now().UTC(),
	}
}
