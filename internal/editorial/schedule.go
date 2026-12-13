package editorial

import "time"

// Clock is the publishing window resolved for a location.
type Clock struct {
	loc        *time.Location
	startH     int
	startM     int
	endH       int
	endM       int
	overnight  bool
	alwaysOpen bool
}

// ClockFor builds the window clock of a profile.
func ClockFor(p Profile) Clock {
	loc, err := time.LoadLocation(p.Timezone)
	if err != nil {
		loc = time.UTC
	}
	sh, sm, _ := parseClock(p.Window.Start)
	eh, em, _ := parseClock(p.Window.End)
	c := Clock{loc: loc, startH: sh, startM: sm, endH: eh, endM: em}
	start, end := sh*60+sm, eh*60+em
	c.alwaysOpen = start == end
	c.overnight = end < start
	return c
}

func (c Clock) minutes(t time.Time) int {
	lt := t.In(c.loc)
	return lt.Hour()*60 + lt.Minute()
}

// InWindow reports whether t is inside the publishing window.
func (c Clock) InWindow(t time.Time) bool {
	if c.alwaysOpen {
		return true
	}
	m := c.minutes(t)
	start, end := c.startH*60+c.startM, c.endH*60+c.endM
	if c.overnight {
		return m >= start || m < end
	}
	return m >= start && m < end
}

// NextOpen returns t if the window is open, otherwise the next window start.
func (c Clock) NextOpen(t time.Time) time.Time {
	if c.InWindow(t) {
		return t
	}
	lt := t.In(c.loc)
	start := time.Date(lt.Year(), lt.Month(), lt.Day(), c.startH, c.startM, 0, 0, c.loc)
	if !start.After(lt) {
		start = start.AddDate(0, 0, 1)
	}
	return start
}

// WindowStart returns when the window that contains t opened. For an always
// open window it returns local midnight of t's day.
func (c Clock) WindowStart(t time.Time) time.Time {
	lt := t.In(c.loc)
	if c.alwaysOpen {
		return c.DayStart(t)
	}
	start := time.Date(lt.Year(), lt.Month(), lt.Day(), c.startH, c.startM, 0, 0, c.loc)
	if start.After(lt) {
		start = start.AddDate(0, 0, -1)
	}
	return start
}

// DayStart returns local midnight of t's day, used for daily post limits.
func (c Clock) DayStart(t time.Time) time.Time {
	lt := t.In(c.loc)
	return time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, c.loc)
}

// Plan returns the earliest time a new post may go out. Urgent posts that pass
// the channel's urgent threshold skip the window.
func Plan(p Profile, now time.Time, importance float64, urgent bool) (notBefore time.Time, bypassWindow bool) {
	if urgent && importance >= p.UrgentMinImportance {
		return now, true
	}
	return ClockFor(p).NextOpen(now), false
}

// Gate decides whether the publisher may send a post right now.
type Gate struct {
	Now            time.Time
	LastPublished  time.Time // zero if never
	PublishedToday int
}

// MinUrgentGap is the minimal distance between any two posts in one channel,
// even for urgent news.
const MinUrgentGap = 5 * time.Minute

// Allows reports whether a post with the given urgency may be sent.
func (g Gate) Allows(p Profile, urgentBypass bool) (bool, string) {
	clock := ClockFor(p)
	sinceLast := g.Now.Sub(g.LastPublished)
	if urgentBypass {
		if !g.LastPublished.IsZero() && sinceLast < MinUrgentGap {
			return false, "urgent gap"
		}
		return true, ""
	}
	if !clock.InWindow(g.Now) {
		return false, "outside window"
	}
	if g.PublishedToday >= p.MaxPostsPerDay {
		return false, "daily limit"
	}
	if !g.LastPublished.IsZero() && sinceLast < p.MinInterval() {
		return false, "min interval"
	}
	return true, ""
}
