package threads

import "time"

const (
	// MaxPerDay is one Threads post per hour from 08:00 to 22:00 Moscow.
	// Threads allows 250; fourteen stays well under that cap.
	MaxPerDay = 14
	// MinInterval is the minimum gap between two Threads posts.
	MinInterval = time.Hour
	// PollEvery is how often to look for new eDNews posts when none are waiting.
	PollEvery = 20 * time.Minute

	windowStartHour = 8
	windowEndHour   = 22
)

// Clock is the Threads publishing window: 08:00-22:00 Europe/Moscow.
type Clock struct {
	Loc         *time.Location
	StartHour   int
	EndHour     int
	MinInterval time.Duration
	MaxPerDay   int
}

// DefaultClock is the production window.
func DefaultClock() Clock {
	return Clock{
		Loc:         Moscow(),
		StartHour:   windowStartHour,
		EndHour:     windowEndHour,
		MinInterval: MinInterval,
		MaxPerDay:   MaxPerDay,
	}
}

// Moscow returns Europe/Moscow, or a fixed UTC+3 zone when tzdata is missing.
func Moscow() *time.Location {
	loc, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		return time.FixedZone("MSK", 3*60*60)
	}
	return loc
}

func (c Clock) loc() *time.Location {
	if c.Loc != nil {
		return c.Loc
	}
	return time.UTC
}

func (c Clock) startHour() int {
	if c.StartHour == 0 && c.EndHour == 0 {
		return windowStartHour
	}
	return c.StartHour
}

func (c Clock) endHour() int {
	if c.EndHour == 0 {
		return windowEndHour
	}
	return c.EndHour
}

func (c Clock) minInterval() time.Duration {
	if c.MinInterval <= 0 {
		return MinInterval
	}
	return c.MinInterval
}

func (c Clock) maxPerDay() int {
	if c.MaxPerDay <= 0 {
		return MaxPerDay
	}
	return c.MaxPerDay
}

// InWindow reports whether t is inside [start, end).
func (c Clock) InWindow(t time.Time) bool {
	lt := t.In(c.loc())
	m := lt.Hour()*60 + lt.Minute()
	return m >= c.startHour()*60 && m < c.endHour()*60
}

// DayStart is local midnight of t.
func (c Clock) DayStart(t time.Time) time.Time {
	lt := t.In(c.loc())
	return time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, c.loc())
}

// DayEnd is the next local midnight.
func (c Clock) DayEnd(t time.Time) time.Time {
	return c.DayStart(t).AddDate(0, 0, 1)
}

// NextOpen returns t when the window is open, otherwise the next 08:00.
func (c Clock) NextOpen(t time.Time) time.Time {
	if c.InWindow(t) {
		return t
	}
	lt := t.In(c.loc())
	start := time.Date(lt.Year(), lt.Month(), lt.Day(), c.startHour(), 0, 0, 0, c.loc())
	if !start.After(lt) {
		start = start.AddDate(0, 0, 1)
	}
	return start
}

// TomorrowOpen is 08:00 on the next local day, even when today's window
// has not opened yet.
func (c Clock) TomorrowOpen(t time.Time) time.Time {
	lt := t.In(c.loc())
	return time.Date(lt.Year(), lt.Month(), lt.Day(), c.startHour(), 0, 0, 0, c.loc()).AddDate(0, 0, 1)
}

// slotStart is when the i-th post of the local day should go out.
// Fourteen posts across 08:00-22:00 land on the hour: 08:00, 09:00, ... 21:00.
func (c Clock) slotStart(t time.Time, i int) time.Time {
	lt := t.In(c.loc())
	day0 := time.Date(lt.Year(), lt.Month(), lt.Day(), c.startHour(), 0, 0, 0, c.loc())
	window := time.Duration(c.endHour()-c.startHour()) * time.Hour
	n := c.maxPerDay()
	step := window / time.Duration(n)
	if i < 0 {
		i = 0
	}
	return day0.Add(step * time.Duration(i))
}

// NextAttempt is the earliest moment the next Threads post may be published.
// sentToday counts posts already sent (or claimed) in the local day.
// last is the previous send in that day, or zero.
func (c Clock) NextAttempt(now, last time.Time, sentToday int) time.Time {
	if sentToday >= c.maxPerDay() {
		return c.TomorrowOpen(now)
	}
	if !c.InWindow(now) {
		return c.NextOpen(now)
	}
	next := c.slotStart(now, sentToday)
	if next.Before(now) {
		next = now
	}
	if !last.IsZero() && !last.Before(c.DayStart(now)) {
		earliest := last.Add(c.minInterval())
		if next.Before(earliest) {
			next = earliest
		}
	}
	if !c.InWindow(next) {
		return c.TomorrowOpen(now)
	}
	return next
}

// Poll is when to look again if nothing is ready to mirror.
func (c Clock) Poll(now time.Time) time.Time {
	if !c.InWindow(now) {
		return c.NextOpen(now)
	}
	next := now.Add(PollEvery)
	if c.InWindow(next) {
		return next
	}
	return c.TomorrowOpen(now)
}

// Soon waits d, but not past the end of the window.
func (c Clock) Soon(now time.Time, d time.Duration) time.Time {
	if !c.InWindow(now) {
		return c.NextOpen(now)
	}
	next := now.Add(d)
	if c.InWindow(next) {
		return next
	}
	return c.TomorrowOpen(now)
}
