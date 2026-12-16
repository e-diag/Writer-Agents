package threads

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSelectRanksByStoredMetrics(t *testing.T) {
	older := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	newer := older.Add(time.Hour)
	in := []Candidate{
		{PostID: 1, StoryID: 1, ChannelID: ChannelID, Importance: 0.9, Views: 10, PublishedAt: newer},
		{PostID: 2, StoryID: 2, ChannelID: ChannelID, Importance: 0.2, Views: 9, Forwards: 1, PublishedAt: older},
		{PostID: 3, StoryID: 3, ChannelID: ChannelID, Importance: 0.99, Views: 100, Reactions: 1, PublishedAt: older},
		{PostID: 4, StoryID: 4, ChannelID: "edtech", Importance: 1, Views: 100000},
	}
	got := Select(in, nil, 8)
	require.Len(t, got, 3)
	assert.Equal(t, int64(3), got[0].PostID, "100 views and a reaction beat a single forward")
	assert.Equal(t, int64(2), got[1].PostID, "one forward counts as 10 views")
	assert.Equal(t, int64(1), got[2].PostID)
	assert.Equal(t, ChannelID, got[0].ChannelID)
}

func TestSelectUsesImportanceWhenMetricsAreEmpty(t *testing.T) {
	t0 := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	in := []Candidate{
		{PostID: 1, StoryID: 10, ChannelID: ChannelID, Importance: 0.4, PublishedAt: t0},
		{PostID: 2, StoryID: 11, ChannelID: ChannelID, Importance: 0.8, PublishedAt: t0.Add(-time.Hour)},
		{PostID: 3, StoryID: 12, ChannelID: ChannelID, Importance: 0.8, PublishedAt: t0},
	}
	got := Select(in, nil, 8)
	require.Len(t, got, 3)
	assert.Equal(t, int64(3), got[0].PostID, "equal importance: newer post first")
	assert.Equal(t, int64(2), got[1].PostID)
	assert.Equal(t, int64(1), got[2].PostID)
}

func TestSelectSkipsMirroredStoriesAndCapsTheDay(t *testing.T) {
	in := make([]Candidate, 0, 16)
	for i := int64(1); i <= 16; i++ {
		in = append(in, Candidate{
			PostID: i, StoryID: i, ChannelID: ChannelID,
			Views: int(100 - i), PublishedAt: time.Unix(i, 0),
		})
	}
	got := Select(in, map[int64]bool{1: true, 2: true}, 0)
	assert.Len(t, got, MaxPerDay)
	assert.Equal(t, int64(3), got[0].PostID)
	for _, c := range got {
		assert.NotEqual(t, int64(1), c.StoryID)
		assert.NotEqual(t, int64(2), c.StoryID)
	}
}
