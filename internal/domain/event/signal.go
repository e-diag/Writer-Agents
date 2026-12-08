package event

import (
	"time"

	"github.com/google/uuid"
)

type SourceType string

const (
	SourceTypeTelegram SourceType = "telegram"
	SourceTypeRSS      SourceType = "rss"
	SourceTypeTwitter  SourceType = "twitter"
)

type SourceSignal struct {
	IdempotencyKey    string
	SourceID          uuid.UUID
	SourceType        SourceType
	ExternalChannelID int64
	ExternalMessageID int64
	Title             string
	Text              string
	ContentHash       string
	Media             []MediaAsset
	ReceivedAt        time.Time
	Metadata          Metadata
}
