package pipeline

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

func TestDedupMedia(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.jpg")
	b := filepath.Join(dir, "b.jpg")
	c := filepath.Join(dir, "c.jpg")
	require.NoError(t, os.WriteFile(a, []byte("same-bytes"), 0o644))
	require.NoError(t, os.WriteFile(b, []byte("same-bytes"), 0o644))
	require.NoError(t, os.WriteFile(c, []byte("other-bytes"), 0o644))

	in := []MediaItem{
		{Kind: "photo", Path: a, FileUniqueID: "AQAD1"},
		{Kind: "photo", Path: c, FileUniqueID: "AQAD1"},
		{Kind: "photo", Path: b},
		{Kind: "photo", URL: "https://CDN.Example/img.jpg"},
		{Kind: "photo", URL: "https://cdn.example/img.jpg/"},
	}
	got := DedupMedia(in)
	require.Len(t, got, 2, "same file id, same bytes and the same URL collapse")
	assert.Equal(t, a, got[0].Path)
	assert.Equal(t, "https://CDN.Example/img.jpg", got[1].URL)

	sameBytes := DedupMedia([]MediaItem{{Kind: "photo", Path: a}, {Kind: "photo", Path: b}})
	require.Len(t, sameBytes, 1)
	different := DedupMedia([]MediaItem{{Kind: "photo", Path: a}, {Kind: "photo", Path: c}})
	require.Len(t, different, 2)

	album := NormalizeMedia([]MediaItem{{Kind: "photo", Path: a}, {Kind: "photo", Path: b}, {Kind: "photo", Path: c}})
	assert.Len(t, album, 2)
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
	assert.True(t, len(out) > 3 && out[0:3] == "<b>", "first line is bold: %s", out)
	assert.NotContains(t, out, "&lt;b&gt;")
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
