package event_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/timofey/newsroom/internal/domain/event"
)

func TestNewEvent(t *testing.T) {
	source := event.SourceReference{
		SourceID:          uuid.New(),
		TelegramMessageID: 42,
		ContentHash:       "abc123",
		Excerpt:           "OpenAI released GPT-6",
		Reliability:       0.8,
		FetchedAt:         time.Now().UTC(),
	}

	e, err := event.New("OpenAI GPT-6", "Summary", source, "test")
	require.NoError(t, err)
	assert.Equal(t, event.EditorialCollecting, e.EditorialState)
	assert.Equal(t, 1, len(e.Sources))
	assert.Equal(t, 0.8, e.Importance)
}

func TestAttachSource(t *testing.T) {
	source1 := event.SourceReference{
		SourceID:          uuid.New(),
		TelegramMessageID: 1,
		Reliability:       0.8,
		FetchedAt:         time.Now().UTC(),
	}
	e, err := event.New("Title", "Summary", source1, "test")
	require.NoError(t, err)

	source2 := event.SourceReference{
		SourceID:          uuid.New(),
		TelegramMessageID: 2,
		Reliability:       0.6,
		FetchedAt:         time.Now().UTC(),
	}
	err = e.AttachSource(source2, "test")
	require.NoError(t, err)
	assert.Equal(t, 2, len(e.Sources))
	assert.InDelta(t, 0.7, e.Importance, 0.001)
}

func TestAttachDuplicateSource(t *testing.T) {
	sourceID := uuid.New()
	source := event.SourceReference{
		SourceID:          sourceID,
		TelegramMessageID: 1,
		FetchedAt:         time.Now().UTC(),
	}
	e, err := event.New("Title", "Summary", source, "test")
	require.NoError(t, err)

	err = e.AttachSource(source, "test")
	assert.ErrorIs(t, err, event.ErrDuplicateSource)
}

func TestTransitionTo(t *testing.T) {
	source := event.SourceReference{SourceID: uuid.New(), FetchedAt: time.Now().UTC()}
	e, err := event.New("Title", "Summary", source, "test")
	require.NoError(t, err)

	err = e.TransitionTo(event.EditorialMerging, "merge-worker")
	require.NoError(t, err)
	assert.Equal(t, event.EditorialMerging, e.EditorialState)

	err = e.TransitionTo(event.EditorialCollecting, "test")
	assert.ErrorIs(t, err, event.ErrInvalidTransition)
}

func TestReject(t *testing.T) {
	source := event.SourceReference{SourceID: uuid.New(), FetchedAt: time.Now().UTC()}
	e, err := event.New("Title", "Summary", source, "test")
	require.NoError(t, err)

	e.Reject("advertisement detected", "fact-checker")
	assert.Equal(t, event.EditorialRejected, e.EditorialState)
	assert.Equal(t, event.PublicationCancelled, e.PublicationStatus)
}
