package threads

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/timofey/newsroom/internal/pipeline"
)

func TestPublicPhotoURL(t *testing.T) {
	items := []pipeline.MediaItem{
		{Kind: "video", URL: "https://cdn.example/v.mp4"},
		{Kind: "photo", URL: "/data/media/a.jpg"},
		{Kind: "photo", URL: "https://cdn.example/a.jpg"},
	}
	assert.Equal(t, "https://cdn.example/a.jpg", PublicPhotoURL(items))

	local := []pipeline.MediaItem{{Kind: "photo", Path: "/data/media/a.jpg", URL: "http://127.0.0.1/a.jpg"}}
	assert.Empty(t, PublicPhotoURL(local))
	assert.Equal(t, ChannelLink, PostLink(nil))
	assert.Equal(t, ChannelLink+"/15", PostLink([]int64{15, 16}))
}

func TestPublicURLRejectsPrivateHosts(t *testing.T) {
	ok := []string{"https://cdn.example/a.jpg", "http://images.example/x.png"}
	for _, raw := range ok {
		got, yes := PublicURL(raw)
		assert.True(t, yes, raw)
		assert.Equal(t, raw, got)
	}
	bad := []string{
		"",
		"/data/media/a.jpg",
		"file:///data/media/a.jpg",
		"http://127.0.0.1/a.jpg",
		"http://localhost/a.jpg",
		"http://10.0.0.5/a.jpg",
		"http://192.168.0.2/a.jpg",
		"https://api.telegram.org/file/botTOKEN/x.jpg",
		"https://t.me/ediagNews/1",
		"https://user:pass@cdn.example/a.jpg",
	}
	for _, raw := range bad {
		_, yes := PublicURL(raw)
		assert.False(t, yes, raw)
	}
}
