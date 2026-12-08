package xsource

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/timofey/newsroom/internal/ingest"
	"github.com/timofey/newsroom/internal/testdb"
)

func TestNewer(t *testing.T) {
	assert.True(t, newer("100", "99"))
	assert.True(t, newer("200", "199"))
	assert.False(t, newer("199", "200"))
	assert.False(t, newer("5", "5"))
}

func TestPollUsernames(t *testing.T) {
	pool := testdb.Open(t)
	ctx := context.Background()
	var sinceSeen []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/img.jpg" {
			assert.Equal(t, "Bearer xt", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/users/by":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"id": "1", "username": "OpenAI", "name": "OpenAI"}}})
		case "/users/1/tweets":
			sinceSeen = append(sinceSeen, r.URL.Query().Get("since_id"))
			if r.URL.Query().Get("since_id") != "" {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}, "meta": map[string]any{}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []any{map[string]any{"id": "500", "text": "short", "author_id": "1", "created_at": "2026-12-08T10:00:00Z",
					"note_tweet": map[string]string{"text": "Длинный пост про новую модель для разработчиков"}, "attachments": map[string]any{"media_keys": []string{"m1"}}}},
				"includes": map[string]any{"media": []any{map[string]string{"media_key": "m1", "type": "photo", "url": srv.URL + "/img.jpg"}}},
				"meta":     map[string]any{"newest_id": "500"},
			})
		case "/img.jpg":
			_, _ = w.Write([]byte("jpegdata"))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	media := t.TempDir()
	c := &Collector{
		Pool: pool, Ingest: &ingest.Service{Pool: pool, MediaDir: media}, Token: "xt", Base: srv.URL,
		Usernames: []string{"OpenAI"}, MediaDir: media, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), HTTP: srv.Client(),
	}
	require.NoError(t, c.Poll(ctx))
	require.NoError(t, c.Poll(ctx))
	assert.Equal(t, []string{"", "500"}, sinceSeen)

	var text, url string
	var mediaRaw []byte
	require.NoError(t, pool.QueryRow(ctx, `SELECT text, url, media FROM signals`).Scan(&text, &url, &mediaRaw))
	assert.Equal(t, "Длинный пост про новую модель для разработчиков", text)
	assert.Equal(t, "https://x.com/OpenAI/status/500", url)
	assert.Contains(t, string(mediaRaw), media)
}
