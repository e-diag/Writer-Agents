package event

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

var (
	ErrVersionConflict   = errors.New("event version conflict")
	ErrInvalidTransition = errors.New("invalid editorial state transition")
	ErrDuplicateSource   = errors.New("source reference already attached")
)

const MaxExcerptLen = 500

type Event struct {
	ID                uuid.UUID
	Title             string
	Summary           string
	Sources           []SourceReference
	Media             []MediaAsset
	Embedding         []float32
	Entities          []Entity
	Importance        float64
	Confidence        float64
	EditorialState    EditorialState
	PublicationStatus PublicationStatus
	RelatedEvents     []uuid.UUID
	History           []Revision
	Metadata          Metadata
	CreatedAt         time.Time
	UpdatedAt         time.Time
	Version           int
}

type SourceReference struct {
	ID                uuid.UUID
	SourceID          uuid.UUID
	TelegramMessageID int64
	ContentHash       string
	Excerpt           string
	Reliability       float64
	FetchedAt         time.Time
}

type MediaAsset struct {
	ID        uuid.UUID
	MediaType string
	FileID    string
	URL       string
	SortOrder int
}

type Entity struct {
	ID         uuid.UUID
	EntityType string
	Name       string
	Attributes map[string]string
}

type Revision struct {
	ID        uuid.UUID
	Action    string
	Actor     string
	Snapshot  json.RawMessage
	CreatedAt time.Time
}

type Metadata map[string]any

func New(title, summary string, source SourceReference, actor string) (*Event, error) {
	if title == "" {
		return nil, errors.New("event title is required")
	}
	now := time.Now().UTC()
	source.Excerpt = truncateExcerpt(source.Excerpt)

	e := &Event{
		ID:                uuid.New(),
		Title:             title,
		Summary:           summary,
		Sources:           []SourceReference{source},
		EditorialState:    EditorialCollecting,
		PublicationStatus: PublicationNone,
		Importance:        source.Reliability,
		Confidence:        0.5,
		Metadata:          Metadata{},
		CreatedAt:         now,
		UpdatedAt:         now,
		Version:           1,
	}
	e.History = []Revision{{
		ID:        uuid.New(),
		Action:    "created",
		Actor:     actor,
		CreatedAt: now,
	}}
	return e, nil
}

func (e *Event) AttachSource(source SourceReference, actor string) error {
	source.Excerpt = truncateExcerpt(source.Excerpt)
	for _, existing := range e.Sources {
		if existing.SourceID == source.SourceID && existing.TelegramMessageID == source.TelegramMessageID {
			return ErrDuplicateSource
		}
	}
	e.Sources = append(e.Sources, source)
	e.recalculateImportance()
	e.appendHistory("source_added", actor, nil)
	e.UpdatedAt = time.Now().UTC()
	e.Version++
	return nil
}

func (e *Event) TransitionTo(state EditorialState, actor string) error {
	if !e.EditorialState.CanTransitionTo(state) {
		return ErrInvalidTransition
	}
	e.EditorialState = state
	e.appendHistory("state_changed", actor, nil)
	e.UpdatedAt = time.Now().UTC()
	e.Version++
	return nil
}

func (e *Event) Reject(reason, actor string) {
	e.EditorialState = EditorialRejected
	e.PublicationStatus = PublicationCancelled
	e.Metadata["rejection_reason"] = reason
	e.appendHistory("rejected", actor, nil)
	e.UpdatedAt = time.Now().UTC()
	e.Version++
}

func (e *Event) recalculateImportance() {
	if len(e.Sources) == 0 {
		return
	}
	var sum float64
	for _, s := range e.Sources {
		sum += s.Reliability
	}
	e.Importance = sum / float64(len(e.Sources))
}

func (e *Event) appendHistory(action, actor string, snapshot json.RawMessage) {
	e.History = append(e.History, Revision{
		ID:        uuid.New(),
		Action:    action,
		Actor:     actor,
		Snapshot:  snapshot,
		CreatedAt: time.Now().UTC(),
	})
}

func truncateExcerpt(s string) string {
	runes := []rune(s)
	if len(runes) <= MaxExcerptLen {
		return s
	}
	return string(runes[:MaxExcerptLen])
}
