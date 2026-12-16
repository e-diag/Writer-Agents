package ops

import (
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

type fakePub struct {
	last     time.Time
	restarts int
}

func (f *fakePub) LastTick() time.Time { return f.last }
func (f *fakePub) RestartLoop()        { f.restarts++ }

func TestWatchPublisherStuckRestartThenAlert(t *testing.T) {
	fp := &fakePub{}
	o := &Ops{Publisher: fp, Log: slog.New(slog.DiscardHandler)}
	t0 := time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)
	stuck := PublisherHealth{Overdue: 5, Publishable: 5, Silent: true, SilentFor: 45 * time.Minute}

	// First detection: restart the loop, no alert.
	alert, expected := o.watchPublisher(stuck, t0)
	assert.False(t, alert)
	assert.False(t, expected)
	assert.Equal(t, 1, fp.restarts)

	// Within the grace period: still no alert, no second restart.
	alert, _ = o.watchPublisher(stuck, t0.Add(5*time.Minute))
	assert.False(t, alert)
	assert.Equal(t, 1, fp.restarts)

	// Still stuck after the grace period: alert.
	alert, _ = o.watchPublisher(stuck, t0.Add(11*time.Minute))
	assert.True(t, alert)
}

func TestWatchPublisherRestartHeals(t *testing.T) {
	fp := &fakePub{}
	o := &Ops{Publisher: fp, Log: slog.New(slog.DiscardHandler)}
	t0 := time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)
	stuck := PublisherHealth{Overdue: 3, Publishable: 3, LoopStale: true}

	alert, _ := o.watchPublisher(stuck, t0)
	assert.False(t, alert)
	assert.Equal(t, 1, fp.restarts)

	// Publishing recovered: no alert, state reset.
	alert, expected := o.watchPublisher(PublisherHealth{Overdue: 1}, t0.Add(2*time.Minute))
	assert.False(t, alert)
	assert.True(t, expected)
	assert.True(t, o.heal.attemptedAt.IsZero())
}

func TestWatchPublisherDailyLimitIsNotStuck(t *testing.T) {
	fp := &fakePub{}
	o := &Ops{Publisher: fp, Log: slog.New(slog.DiscardHandler)}
	now := time.Date(2026, 12, 16, 18, 7, 0, 0, time.UTC)
	// Overdue posts exist, but every channel hit its daily limit.
	h := PublisherHealth{Overdue: 22, Publishable: 0, Silent: true, SilentFor: 93 * time.Minute}
	assert.False(t, h.Stuck())
	alert, expected := o.watchPublisher(h, now)
	assert.False(t, alert)
	assert.True(t, expected)
	assert.Equal(t, 0, fp.restarts)
	assert.Contains(t, overdueNote(h), "22")
}

func TestWatchPublisherEmptyQueueAtCap(t *testing.T) {
	fp := &fakePub{}
	o := &Ops{Publisher: fp, Log: slog.New(slog.DiscardHandler)}
	now := time.Date(2026, 12, 16, 18, 7, 0, 0, time.UTC)
	// Drafts are no longer written after the cap, so the queue is empty.
	h := PublisherHealth{Overdue: 0, Publishable: 0, Accepting: 0, Silent: true, SilentFor: 3 * time.Hour}
	assert.False(t, h.Stuck())
	alert, expected := o.watchPublisher(h, now)
	assert.False(t, alert)
	assert.True(t, expected)
	assert.Equal(t, 0, fp.restarts)
}

func TestWatchPublisherRoomWithoutQueueIsNotExpected(t *testing.T) {
	o := &Ops{Publisher: &fakePub{}, Log: slog.New(slog.DiscardHandler)}
	now := time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)
	// A channel is under the cap and inside the window, but the pipeline
	// produced nothing. Silence is not expected; the time threshold may alert.
	h := PublisherHealth{Accepting: 1, Silent: true, SilentFor: 2 * time.Hour}
	alert, expected := o.watchPublisher(h, now)
	assert.False(t, alert)
	assert.False(t, expected)
}

func TestPublisherStalled(t *testing.T) {
	now := time.Now()
	o := &Ops{}
	assert.False(t, o.PublisherStalled(now))
	fp := &fakePub{last: now.Add(-10 * time.Second)}
	o.Publisher = fp
	assert.False(t, o.PublisherStalled(now))
	fp.last = now.Add(-5 * time.Minute)
	assert.True(t, o.PublisherStalled(now))
}
