package threads

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func testClock() Clock {
	c := DefaultClock()
	c.Loc = time.FixedZone("MSK", 3*60*60)
	return c
}

func msk(y int, m time.Month, d, hh, mm int) time.Time {
	return time.Date(y, m, d, hh, mm, 0, 0, time.FixedZone("MSK", 3*60*60))
}

func TestWindowMoscow(t *testing.T) {
	c := testClock()
	day := msk(2026, 12, 16, 0, 0)
	assert.False(t, c.InWindow(day.Add(7*time.Hour+59*time.Minute)))
	assert.True(t, c.InWindow(msk(2026, 12, 16, 8, 0)))
	assert.True(t, c.InWindow(msk(2026, 12, 16, 21, 59)))
	assert.False(t, c.InWindow(msk(2026, 12, 16, 22, 0)))

	assert.Equal(t, msk(2026, 12, 16, 8, 0), c.NextOpen(msk(2026, 12, 16, 7, 30)))
	assert.Equal(t, msk(2026, 12, 17, 8, 0), c.NextOpen(msk(2026, 12, 16, 22, 0)))
	open := msk(2026, 12, 16, 12, 0)
	assert.Equal(t, open, c.NextOpen(open))
}

func TestSlotsAreOneHourApart(t *testing.T) {
	c := testClock()
	day := msk(2026, 12, 16, 12, 0)
	prev := c.slotStart(day, 0)
	assert.Equal(t, msk(2026, 12, 16, 8, 0), prev)
	for i := 1; i < MaxPerDay; i++ {
		cur := c.slotStart(day, i)
		assert.Equal(t, time.Hour, cur.Sub(prev), "slot %d", i)
		assert.True(t, c.InWindow(cur), cur.String())
		prev = cur
	}
	assert.Equal(t, msk(2026, 12, 16, 21, 0), prev)
	assert.Equal(t, 14, MaxPerDay)
}

func TestNextAttemptSpreadsAndKeepsAnHour(t *testing.T) {
	c := testClock()
	start := msk(2026, 12, 16, 8, 0)
	assert.Equal(t, start, c.NextAttempt(start, time.Time{}, 0))

	second := c.NextAttempt(start, start, 1)
	assert.Equal(t, msk(2026, 12, 16, 9, 0), second)

	// A post 20 minutes ago blocks the next one until an hour has passed,
	// even when the nominal slot is already due.
	now := msk(2026, 12, 16, 9, 50)
	last := msk(2026, 12, 16, 9, 30)
	got := c.NextAttempt(now, last, 1)
	assert.Equal(t, last.Add(time.Hour), got)
	assert.GreaterOrEqual(t, got.Sub(last), MinInterval)

	assert.Equal(t, msk(2026, 12, 17, 8, 0), c.NextAttempt(msk(2026, 12, 16, 12, 0), start, MaxPerDay))
	assert.Equal(t, msk(2026, 12, 16, 8, 0), c.NextAttempt(msk(2026, 12, 16, 7, 0), time.Time{}, 0))
	assert.Equal(t, msk(2026, 12, 17, 8, 0), c.NextAttempt(msk(2026, 12, 16, 22, 30), time.Time{}, 0))
}

func TestPollStaysInsideTheWindow(t *testing.T) {
	c := testClock()
	now := msk(2026, 12, 16, 12, 0)
	assert.Equal(t, now.Add(PollEvery), c.Poll(now))
	late := msk(2026, 12, 16, 21, 50)
	assert.Equal(t, msk(2026, 12, 17, 8, 0), c.Poll(late))
}
