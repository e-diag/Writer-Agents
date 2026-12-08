package draft

import (
	"time"

	"github.com/google/uuid"
)

type Status string

const (
	StatusPending  Status = "pending"
	StatusApproved Status = "approved"
	StatusRejected Status = "rejected"
	StatusPublished Status = "published"
)

type Content struct {
	Text      string
	ParseMode string
	Entities  []MessageEntity
}

type MessageEntity struct {
	Type   string `json:"type"`
	Offset int    `json:"offset"`
	Length int    `json:"length"`
	URL    string `json:"url,omitempty"`
}

type InlineButton struct {
	Text string `json:"text"`
	URL  string `json:"url,omitempty"`
	Data string `json:"callback_data,omitempty"`
}

type InlineKeyboard struct {
	Rows [][]InlineButton `json:"rows"`
}

type MediaItem struct {
	Type    string `json:"type"`
	FileID  string `json:"file_id,omitempty"`
	URL     string `json:"url,omitempty"`
	Caption string `json:"caption,omitempty"`
}

type Draft struct {
	ID             uuid.UUID
	EventID        uuid.UUID
	ChannelID      uuid.UUID
	Content        Content
	MediaGroup     []MediaItem
	InlineKeyboard *InlineKeyboard
	Status         Status
	CreatedAt      time.Time
}

func New(eventID, channelID uuid.UUID, content Content) *Draft {
	return &Draft{
		ID:        uuid.New(),
		EventID:   eventID,
		ChannelID: channelID,
		Content:   content,
		Status:    StatusPending,
		CreatedAt: time.Now().UTC(),
	}
}
