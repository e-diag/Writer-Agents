package source

import (
	"time"

	"github.com/google/uuid"
)

type Source struct {
	ID                uuid.UUID
	TelegramChannelID int64
	Username          string
	Title             string
	ReliabilityScore  float64
	DiscoveredAt      time.Time
	IsActive          bool
}

func New(telegramChannelID int64, username, title string) *Source {
	return &Source{
		ID:                uuid.New(),
		TelegramChannelID: telegramChannelID,
		Username:          username,
		Title:             title,
		ReliabilityScore:  0.5,
		DiscoveredAt:      time.Now().UTC(),
		IsActive:          true,
	}
}
