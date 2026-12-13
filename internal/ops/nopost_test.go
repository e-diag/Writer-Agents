package ops_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/timofey/newsroom/internal/editorial"
	"github.com/timofey/newsroom/internal/ops"
)

func TestNoPostsSince(t *testing.T) {
	msk, _ := time.LoadLocation("Europe/Moscow")
	prof := editorial.Profile{ID: "ednews", Timezone: "Europe/Moscow", Window: editorial.Window{Start: "08:00", End: "22:00"}}
	at := func(h, m int) time.Time { return time.Date(2026, 12, 13, h, m, 0, 0, msk) }
	ptr := func(t time.Time) *time.Time { return &t }
	profiles := []editorial.Profile{prof}

	// Last post 12:14, now 15:46: silence counts from 12:14.
	ref, ok := ops.NoPostsSince([]ops.ChannelStatus{{ID: "ednews", LastPublished: ptr(at(12, 14))}}, profiles, at(15, 46))
	assert.True(t, ok)
	assert.Equal(t, at(12, 14), ref)

	// Last post yesterday evening, now 08:30: silence counts from 08:00, under 90 minutes.
	yesterday := time.Date(2026, 12, 12, 21, 50, 0, 0, msk)
	ref, ok = ops.NoPostsSince([]ops.ChannelStatus{{ID: "ednews", LastPublished: ptr(yesterday)}}, profiles, at(8, 30))
	assert.True(t, ok)
	assert.Equal(t, at(8, 0), ref)

	// Outside the window: no alert.
	_, ok = ops.NoPostsSince([]ops.ChannelStatus{{ID: "ednews", LastPublished: ptr(yesterday)}}, profiles, at(23, 0))
	assert.False(t, ok)

	// Paused channel is ignored.
	_, ok = ops.NoPostsSince([]ops.ChannelStatus{{ID: "ednews", Paused: true}}, profiles, at(15, 0))
	assert.False(t, ok)
}
