package messages

import (
	"time"

	"github.com/google/uuid"
)

type IngestSignal struct {
	IdempotencyKey    string            `json:"idempotency_key"`
	SourceID          uuid.UUID         `json:"source_id"`
	SourceType        string            `json:"source_type"`
	ExternalChannelID int64             `json:"external_channel_id"`
	ExternalMessageID int64             `json:"external_message_id"`
	Title             string            `json:"title"`
	Text              string            `json:"text"`
	ContentHash       string            `json:"content_hash"`
	Media             []MediaItem       `json:"media,omitempty"`
	ReceivedAt        time.Time         `json:"received_at"`
	Metadata          map[string]string `json:"metadata,omitempty"`
}

type MediaItem struct {
	Type   string `json:"type"`
	FileID string `json:"file_id,omitempty"`
	URL    string `json:"url,omitempty"`
}

type SourceDiscovered struct {
	TelegramChannelID int64  `json:"telegram_channel_id"`
	Username          string `json:"username"`
	Title             string `json:"title"`
}

type EventPayload struct {
	EventID        uuid.UUID `json:"event_id"`
	EditorialState string    `json:"editorial_state,omitempty"`
	Action         string    `json:"action,omitempty"`
}

type DraftReady struct {
	DraftID   uuid.UUID `json:"draft_id"`
	EventID   uuid.UUID `json:"event_id"`
	ChannelID uuid.UUID `json:"channel_id"`
}

type PublicationCompleted struct {
	PublicationID     uuid.UUID `json:"publication_id"`
	EventID           uuid.UUID `json:"event_id"`
	ChannelID         uuid.UUID `json:"channel_id"`
	TelegramMessageID int64     `json:"telegram_message_id"`
	PublishedAt       time.Time `json:"published_at"`
}

type AnalyticsSnapshotCreated struct {
	SnapshotID    uuid.UUID `json:"snapshot_id"`
	PublicationID uuid.UUID `json:"publication_id"`
	ChannelID     uuid.UUID `json:"channel_id"`
	Views         int       `json:"views"`
}
