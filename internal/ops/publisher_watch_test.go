package ops

import (
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

type fakePub struct {
	last     time.Time
	started  time.Time
	restarts int
}

func (f *fakePub) LastTick() time.Time  { return f.last }
func (f *fakePub) StartedAt() time.Time { return f.started }
func (f *fakePub) RestartLoop()         { f.restarts++ }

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

func TestStartupBacklogDoesNotRestartWithinGrace(t *testing.T) {
	started := time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)
	fp := &fakePub{started: started, last: started}
	o := &Ops{Publisher: fp, Log: slog.New(slog.DiscardHandler)}
	// The queue is large and the previous post is hours old: daily caps had
	// blocked publishing before this process started.
	last := started.Add(-6 * time.Hour)
	now := started.Add(2 * time.Minute)
	h := PublisherHealth{Overdue: 40, Publishable: 40, Accepting: 1}
	o.notePublisherActivity(&h, last, true, now)
	assert.True(t, h.InGrace)
	assert.Less(t, h.SilentFor, StuckAfter)
	assert.False(t, h.Stuck())
	alert, expected := o.watchPublisher(h, now)
	assert.False(t, alert)
	assert.False(t, expected)
	assert.Equal(t, 0, fp.restarts)

	// The first tick is still in flight, long enough to look stale, but the
	// startup grace has not elapsed.
	fp.last = started
	now = started.Add(4 * time.Minute)
	h = PublisherHealth{Overdue: 40, Publishable: 40, Accepting: 1}
	o.notePublisherActivity(&h, last, true, now)
	assert.True(t, h.InGrace)
	assert.False(t, h.Stuck())
	_, _ = o.watchPublisher(h, now)
	assert.Equal(t, 0, fp.restarts)

	// Just past the grace the loop is ticking and the old gap still must not
	// count: progress is the last tick, not the post from before startup.
	now = started.Add(o.startupGrace() + time.Minute)
	fp.last = now.Add(-5 * time.Second)
	h = PublisherHealth{Overdue: 40, Publishable: 40, Accepting: 1}
	o.notePublisherActivity(&h, last, true, now)
	assert.False(t, h.InGrace)
	assert.False(t, h.Silent)
	assert.False(t, h.Stuck())
	_, _ = o.watchPublisher(h, now)
	assert.Equal(t, 0, fp.restarts)
	assert.GreaterOrEqual(t, o.startupGrace(), PublisherStartupGrace+publishTickSlack)
}

func TestBlockedPublishingDoesNotCountAsStuck(t *testing.T) {
	started := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	fp := &fakePub{started: started, last: started}
	o := &Ops{Publisher: fp, Log: slog.New(slog.DiscardHandler)}
	last := started.Add(-time.Hour)

	// Daily cap (or a pause, or a closed window): overdue posts exist, but
	// nothing may go out. That is not a stuck publisher and it does not alert.
	capped := started.Add(2 * time.Hour)
	fp.last = capped.Add(-time.Minute)
	h := PublisherHealth{Overdue: 22, Publishable: 0, Accepting: 0, Silent: true, SilentFor: 3 * time.Hour}
	assert.False(t, h.Stuck())
	alert, expected := o.watchPublisher(h, capped)
	assert.False(t, alert)
	assert.True(t, expected)
	assert.Equal(t, 0, fp.restarts)

	// Remember the block, then the cap lifts. Silence starts when publishing
	// became possible again, not at the old post.
	o.notePublisherActivity(&h, last, true, capped)
	open := capped.Add(time.Minute)
	fp.last = open.Add(-2 * time.Minute) // ticking, not stale
	h = PublisherHealth{Overdue: 22, Publishable: 22, Accepting: 1}
	o.notePublisherActivity(&h, last, true, open)
	assert.False(t, h.InGrace)
	assert.False(t, h.Silent)
	assert.Less(t, h.SilentFor, StuckAfter)
	assert.False(t, h.Stuck())
	_, _ = o.watchPublisher(h, open)
	assert.Equal(t, 0, fp.restarts)

	// Outside the window the silence clock does not run.
	h = PublisherHealth{Overdue: 22, Publishable: 0, Accepting: 0}
	o.notePublisherActivity(&h, last, false, open)
	assert.False(t, h.Silent)
	assert.False(t, h.Stuck())
}

func TestStaleLoopAfterGraceRestarts(t *testing.T) {
	started := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	fp := &fakePub{started: started, last: started}
	o := &Ops{Publisher: fp, Log: slog.New(slog.DiscardHandler)}
	now := started.Add(o.startupGrace() + LoopStaleAfter + time.Minute)
	h := PublisherHealth{Overdue: 8, Publishable: 8, Accepting: 1}
	o.notePublisherActivity(&h, started.Add(-5*time.Hour), true, now)
	assert.False(t, h.InGrace)
	assert.True(t, h.LoopStale)
	assert.True(t, h.Stuck())
	alert, _ := o.watchPublisher(h, now)
	assert.False(t, alert)
	assert.Equal(t, 1, fp.restarts)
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
