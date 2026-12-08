package publication

import (
	"time"

	"github.com/google/uuid"
)

type Decision string

const (
	DecisionNow      Decision = "now"
	DecisionDelayed  Decision = "delayed"
	DecisionDigest   Decision = "digest"
	DecisionMerged   Decision = "merged"
	DecisionHold     Decision = "hold"
)

type Status string

const (
	StatusScheduled Status = "scheduled"
	StatusPublished Status = "published"
	StatusFailed    Status = "failed"
	StatusCancelled Status = "cancelled"
)

type Publication struct {
	ID                uuid.UUID
	DraftID           uuid.UUID
	EventID           uuid.UUID
	ChannelID         uuid.UUID
	TelegramMessageID int64
	Decision          Decision
	DecisionReason    string
	ScheduledFor      *time.Time
	PublishedAt       *time.Time
	Status            Status
}

func NewScheduled(draftID, eventID, channelID uuid.UUID, decision Decision, reason string, scheduledFor time.Time) *Publication {
	return &Publication{
		ID:             uuid.New(),
		DraftID:        draftID,
		EventID:        eventID,
		ChannelID:      channelID,
		Decision:       decision,
		DecisionReason: reason,
		ScheduledFor:   &scheduledFor,
		Status:         StatusScheduled,
	}
}

func (p *Publication) MarkPublished(messageID int64, at time.Time) {
	p.TelegramMessageID = messageID
	p.PublishedAt = &at
	p.Status = StatusPublished
}
