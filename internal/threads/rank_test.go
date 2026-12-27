package threads

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSelectSkipsTragedies(t *testing.T) {
	t0 := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	in := []Candidate{
		{PostID: 1, StoryID: 1, ChannelID: ChannelID, Text: "Умерла Татьяна Тарасова.", Importance: 0.9, PublishedAt: t0},
		{PostID: 2, StoryID: 2, ChannelID: ChannelID, Text: "В ДТП погибли три человека.", Importance: 0.8, PublishedAt: t0},
	}
	got := Select(in, nil, 8)
	assert.Empty(t, got, "only tragedies: the hourly slot stays empty")

	in = append(in, Candidate{
		PostID: 3, StoryID: 3, ChannelID: ChannelID,
		Text: "Путин заявил о безработице в России.", Importance: 0.4, PublishedAt: t0,
	})
	got = Select(in, nil, 8)
	require.Len(t, got, 1)
	assert.Equal(t, int64(3), got[0].PostID)
}

func TestSelectRanksThreadsFitOverFlops(t *testing.T) {
	older := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	newer := older.Add(time.Hour)
	in := []Candidate{
		{PostID: 1, StoryID: 1, ChannelID: ChannelID, Text: "MrBeast устроил раздачу денег подписчикам.", Importance: 0.9, Views: 9000, PublishedAt: newer},
		{PostID: 2, StoryID: 2, ChannelID: ChannelID, Text: "Соцопрос: 12% россиян смотрят статистику.", Importance: 0.8, Views: 8000, PublishedAt: newer},
		{PostID: 3, StoryID: 3, ChannelID: ChannelID, Text: "Цены на авто выросли, рубль просел.", Importance: 0.3, Views: 10, PublishedAt: older},
		{PostID: 4, StoryID: 4, ChannelID: ChannelID, Text: "Медведи-шатуны вышли к людям в Дудинке.", Importance: 0.3, Views: 5, PublishedAt: older},
		{PostID: 5, StoryID: 5, ChannelID: "edtech", Text: "Цены на авто", Importance: 1, Views: 100000},
	}
	got := Select(in, nil, 8)
	require.Len(t, got, 4)
	assert.Equal(t, ChannelID, got[0].ChannelID)
	top := map[int64]bool{got[0].PostID: true, got[1].PostID: true}
	assert.True(t, top[3] && top[4], "wallet and curiosity beat giveaways and dry stats: %+v", ids(got))
	assert.Greater(t, ThreadsFit(in[2].Text), ThreadsFit(in[0].Text))
	assert.Greater(t, ThreadsFit(in[3].Text), ThreadsFit(in[1].Text))
}

func TestSelectUsesImportanceWhenFitIsEqual(t *testing.T) {
	t0 := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	in := []Candidate{
		{PostID: 1, StoryID: 10, ChannelID: ChannelID, Text: "Короткий факт.", Importance: 0.4, PublishedAt: t0},
		{PostID: 2, StoryID: 11, ChannelID: ChannelID, Text: "Короткий факт.", Importance: 0.8, PublishedAt: t0.Add(-time.Hour)},
		{PostID: 3, StoryID: 12, ChannelID: ChannelID, Text: "Короткий факт.", Importance: 0.8, PublishedAt: t0},
	}
	got := Select(in, nil, 8)
	require.Len(t, got, 3)
	assert.Equal(t, int64(3), got[0].PostID, "equal fit: newer post first")
	assert.Equal(t, int64(2), got[1].PostID)
	assert.Equal(t, int64(1), got[2].PostID)
}

func TestSelectSkipsMirroredStoriesAndCapsTheDay(t *testing.T) {
	in := make([]Candidate, 0, 16)
	for i := int64(1); i <= 16; i++ {
		in = append(in, Candidate{
			PostID: i, StoryID: i, ChannelID: ChannelID,
			Text: "Цены на продукты выросли.", Importance: float64(i) / 20,
			PublishedAt: time.Unix(i, 0),
		})
	}
	got := Select(in, map[int64]bool{1: true, 2: true}, 0)
	assert.Len(t, got, MaxPerDay)
	assert.Equal(t, int64(16), got[0].PostID)
	for _, c := range got {
		assert.NotEqual(t, int64(1), c.StoryID)
		assert.NotEqual(t, int64(2), c.StoryID)
	}
}

func ids(in []Candidate) []int64 {
	out := make([]int64, len(in))
	for i, c := range in {
		out[i] = c.PostID
	}
	return out
}
