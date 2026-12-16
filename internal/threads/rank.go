package threads

import (
	"sort"
	"time"
)

// ChannelID is the only Telegram channel mirrored to Threads.
const ChannelID = "ednews"

// Candidate is one published eDNews post considered for the mirror.
type Candidate struct {
	PostID      int64
	StoryID     int64
	ChannelID   string
	Text        string
	Importance  float64
	Views       int
	Reactions   int
	Forwards    int
	PublishedAt time.Time
	ImageURL    string
	Link        string
}

// HasMetrics reports whether stored analytics contributed any engagement.
func HasMetrics(c Candidate) bool {
	return c.Views > 0 || c.Reactions > 0 || c.Forwards > 0
}

// Score ranks a post. When the set has stored views, reactions or forwards,
// one reaction counts as 5 views and one forward as 10. Otherwise the score
// is the importance the pipeline already stored on the post.
func Score(c Candidate, useMetrics bool) float64 {
	if useMetrics {
		return float64(c.Views) + float64(c.Reactions)*5 + float64(c.Forwards)*10
	}
	return c.Importance
}

// Select returns up to limit eDNews posts, best first. Stories listed in
// exclude were already mirrored and are skipped. limit <= 0 means MaxPerDay.
func Select(in []Candidate, exclude map[int64]bool, limit int) []Candidate {
	if limit <= 0 {
		limit = MaxPerDay
	}
	var pool []Candidate
	for _, c := range in {
		if c.ChannelID != ChannelID {
			continue
		}
		if exclude != nil && exclude[c.StoryID] {
			continue
		}
		pool = append(pool, c)
	}
	useMetrics := false
	for _, c := range pool {
		if HasMetrics(c) {
			useMetrics = true
			break
		}
	}
	sort.SliceStable(pool, func(i, j int) bool {
		si, sj := Score(pool[i], useMetrics), Score(pool[j], useMetrics)
		if si != sj {
			return si > sj
		}
		if !pool[i].PublishedAt.Equal(pool[j].PublishedAt) {
			return pool[i].PublishedAt.After(pool[j].PublishedAt)
		}
		return pool[i].PostID > pool[j].PostID
	})
	if len(pool) > limit {
		pool = pool[:limit]
	}
	return pool
}
