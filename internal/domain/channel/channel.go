package channel

import (
	"time"

	"github.com/google/uuid"
)

type LengthPreset string

const (
	LengthShort  LengthPreset = "short"
	LengthMedium LengthPreset = "medium"
	LengthLong   LengthPreset = "long"
)

type Style string

const (
	StyleNews     Style = "news"
	StyleAnalytic Style = "analytic"
	StyleCasual   Style = "casual"
)

type Features struct {
	PremiumEmoji         bool `json:"premium_emoji"`
	Tables               bool `json:"tables"`
	ExpandableBlockquote bool `json:"expandable_blockquote"`
	NewEntities          bool `json:"new_entities"`
	Digests              bool `json:"digests"`
	MergeSimilarEvents   bool `json:"merge_similar_events"`
}

type Schedule struct {
	Timezone        string
	ActiveHours     map[string][]string
	BlackoutPeriods []map[string]string
	OptimalSlots    []string
}

type Channel struct {
	ID                 uuid.UUID
	TelegramChannelID  int64
	Title              string
	AutoPublish        bool
	Schedule           Schedule
	MaxPostsPerDay     int
	MinPublishInterval time.Duration
	Style              Style
	Tone               string
	TargetLength       LengthPreset
	MinImportance      float64
	Features           Features
	SourceIDs          []uuid.UUID
	IsActive           bool
	CreatedAt          time.Time
}

func DefaultFeatures() Features {
	return Features{
		PremiumEmoji:         true,
		Tables:               true,
		ExpandableBlockquote: true,
		NewEntities:          true,
		Digests:              true,
		MergeSimilarEvents:   true,
	}
}
