package ops

import (
	"context"
	"fmt"
	"time"

	"github.com/timofey/newsroom/internal/editorial"
	"github.com/timofey/newsroom/internal/publisher"
)

// PublisherControl is the part of the publisher the watchdog supervises.
type PublisherControl interface {
	LastTick() time.Time
	RestartLoop()
}

// StuckAfter is how long without any publication, while publishable overdue
// posts wait, before the publisher counts as stuck.
const StuckAfter = 30 * time.Minute

// LoopStaleAfter is how long the publish loop may go without completing a tick.
const LoopStaleAfter = 3 * time.Minute

// healGrace is the time a restarted loop gets to publish before the watchdog
// gives up and alerts.
const healGrace = 10 * time.Minute

// PublisherHealth is what the watchdog knows about publishing right now.
type PublisherHealth struct {
	Overdue     int // scheduled posts with not_before < now and not expired
	Publishable int // of those, the ones whose channel would publish now (window, daily limit, interval, pauses)
	// Accepting is how many channels are inside the publishing window and still
	// under MaxPostsPerDay. Zero means a normal post has nowhere to go (daily
	// caps, pauses or a closed window), so a quiet period is not an incident.
	Accepting int
	LoopStale bool // the publish loop has not completed a tick recently
	SilentFor time.Duration
	Silent    bool // no publication for StuckAfter while a window is open
}

// Stuck reports whether posts that could go out now are waiting and nothing
// was published for StuckAfter, or the publish loop itself stopped ticking.
func (h PublisherHealth) Stuck() bool {
	if h.Publishable == 0 {
		return false
	}
	return h.LoopStale || h.Silent
}

type healState struct {
	attemptedAt time.Time
}

// publisherHealth gathers the overdue counts and whether any overdue post is
// allowed to go out right now.
func (o *Ops) publisherHealth(ctx context.Context, st Status, now time.Time) (PublisherHealth, error) {
	var h PublisherHealth
	if err := o.Pool.QueryRow(ctx, `SELECT count(*) FROM posts WHERE status='scheduled' AND not_before < $1 AND expires_at > $1`, now).Scan(&h.Overdue); err != nil {
		return h, err
	}
	pausedGlobal, err := publisher.GlobalPaused(ctx, o.Pool)
	if err != nil {
		return h, err
	}
	if o.Publisher != nil {
		lt := o.Publisher.LastTick()
		h.LoopStale = lt.IsZero() || now.Sub(lt) > LoopStaleAfter
	}
	if ref, ok := NoPostsSince(st.Channels, o.Profiles, now); ok {
		h.SilentFor = now.Sub(ref)
		h.Silent = h.SilentFor > StuckAfter
	}
	if pausedGlobal || st.Paused {
		return h, nil
	}
	for _, c := range st.Channels {
		if c.Paused {
			continue
		}
		var prof editorial.Profile
		found := false
		for _, p := range o.Profiles {
			if p.ID == c.ID && !p.Disabled {
				prof, found = p, true
				break
			}
		}
		if !found {
			continue
		}
		var due, dueUrgent int
		if err := o.Pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE urgent) FROM posts
			WHERE channel_id=$1 AND status='scheduled' AND not_before <= $2 AND expires_at > $2`, c.ID, now).Scan(&due, &dueUrgent); err != nil {
			return h, err
		}
		clock := editorial.ClockFor(prof)
		var last *time.Time
		var today int
		if err := o.Pool.QueryRow(ctx, `SELECT max(published_at), count(*) FILTER (WHERE published_at >= $2)
			FROM posts WHERE channel_id=$1 AND status IN ('published','dry_run')`, c.ID, clock.DayStart(now)).Scan(&last, &today); err != nil {
			return h, err
		}
		// A normal post could still be written and sent: the window is open and
		// the Moscow day has room under MaxPostsPerDay. The interval is not part
		// of this, the 90 minute silence threshold is longer than any interval.
		if clock.InWindow(now) && today < prof.MaxPostsPerDay {
			h.Accepting++
		}
		if due == 0 {
			continue
		}
		gate := editorial.Gate{Now: now, PublishedToday: today}
		if last != nil {
			gate.LastPublished = *last
		}
		if ok, _ := gate.Allows(prof, false); ok {
			h.Publishable += due
		} else if dueUrgent > 0 {
			if ok, _ := gate.Allows(prof, true); ok {
				h.Publishable += dueUrgent
			}
		}
	}
	return h, nil
}

// watchPublisher is the self-healing step. When publishable posts are overdue
// and nothing is published, it restarts the publish loop once. It returns
// alertNow=false while the restart is given time to work, and true when the
// publisher is still stuck afterwards. When nothing is stuck it reports
// whether silence is expected, in which case no alert is needed: every channel
// is at its daily cap, paused or outside the window (even with an empty
// queue), or overdue posts are waiting only on the interval.
func (o *Ops) watchPublisher(h PublisherHealth, now time.Time) (alertNow bool, expectedSilence bool) {
	if !h.Stuck() {
		o.heal = healState{}
		held := h.Overdue > 0 && h.Publishable == 0
		return false, h.Accepting == 0 || held
	}
	if o.heal.attemptedAt.IsZero() {
		o.heal.attemptedAt = now
		if o.Publisher != nil {
			o.Publisher.RestartLoop()
			o.Log.Warn("publisher stuck: restarting publish loop", "overdue", h.Overdue, "publishable", h.Publishable, "loop_stale", h.LoopStale)
		} else {
			o.Log.Warn("publisher stuck, but this process has no publisher loop to restart", "overdue", h.Overdue)
		}
		return false, false
	}
	if now.Sub(o.heal.attemptedAt) < healGrace {
		return false, false
	}
	return true, false
}

// overdueNote is appended to the no-posts alert.
func overdueNote(h PublisherHealth) string {
	return fmt.Sprintf(" Просроченных запланированных постов: %d (из них можно опубликовать сейчас: %d).", h.Overdue, h.Publishable)
}

// PublisherStalled reports whether the publish loop stopped completing ticks.
// /readyz fails in that case.
func (o *Ops) PublisherStalled(now time.Time) bool {
	if o.Publisher == nil {
		return false
	}
	lt := o.Publisher.LastTick()
	// Zero means the loop has not started yet (process startup).
	return !lt.IsZero() && now.Sub(lt) > LoopStaleAfter
}
