package pipeline

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/timofey/newsroom/internal/editorial"
)

func TestIsInside(t *testing.T) {
	assert.True(t, IsInside("/data/media", "/data/media/a.jpg"))
	assert.True(t, IsInside("/data/media/", "/data/media/sub/a.jpg"))
	assert.False(t, IsInside("/data/media", "/data/media"))
	assert.False(t, IsInside("/data/media", "/data/media/../secret"))
	assert.False(t, IsInside("/data/media", "/etc/passwd"))
	assert.False(t, IsInside("/data/media", "/data/media2/a.jpg"))
}

func TestNormalizeMedia(t *testing.T) {
	assert.Nil(t, NormalizeMedia(nil))
	in := []MediaItem{{Kind: "photo"}, {Kind: "animation", Path: "a.mp4"}, {Kind: "video"}}
	assert.Equal(t, []MediaItem{{Kind: "animation", Path: "a.mp4"}}, NormalizeMedia(in))
	many := make([]MediaItem, 13)
	assert.Len(t, NormalizeMedia(many), 10)
}

func TestPrefilter(t *testing.T) {
	assert.Equal(t, "source inactive", prefilter("достаточно длинный текст новости про технологии", SignalMeta{}, false))
	assert.Equal(t, "too little text", prefilter("🔥🔥", SignalMeta{}, true))
	assert.Equal(t, "war topic", prefilter("Ночью был обстрел приграничного города, есть пострадавшие", SignalMeta{}, true))
	assert.Contains(t, prefilter("Реклама. ООО Ромашка, erid: 2SDnjcabcdef. Лучший курс", SignalMeta{}, true), "ad:")
	assert.Equal(t, "", prefilter("Госдума приняла закон о маркировке рекламы у блогеров", SignalMeta{}, true), "politics passes")
}

func TestFinish(t *testing.T) {
	ps, _ := editorial.LoadProfiles("", "Europe/Moscow")
	p := &Pipeline{Profiles: ps}
	var news, tech editorial.Profile
	for _, pr := range ps {
		switch pr.ID {
		case "ednews":
			news = pr
		case "edtech":
			tech = pr
		}
	}
	out := p.Finish(news, "Новость — важная… Подробнее у @source, Tom & Jerry")
	assert.NotContains(t, out, "—")
	assert.NotContains(t, out, "…")
	assert.NotContains(t, out, "@source")
	assert.Contains(t, out, "&amp;")
	assert.Equal(t, 1, countSuffix(out, "eDNews"))
	assert.Equal(t, out, p.Finish(news, out), "Finish is idempotent")
	assert.NotContains(t, p.Finish(tech, "Текст"), "eDNews")
}

func countSuffix(s, sig string) int {
	n := 0
	for i := 0; i+len(sig) <= len(s); i++ {
		if s[i:i+len(sig)] == sig {
			n++
		}
	}
	return n
}
