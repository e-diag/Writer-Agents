package strayclash

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/timofey/newsroom/internal/config"
)

func TestXRotation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		ttl   int
		retry bool
	}{{"expired", -1, false}, {"early", 590, false}, {"unauthorized", 7200, true}} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "token.json")
			require.NoError(t, os.WriteFile(path, fmt.Appendf(nil, `{"access_token":"old","refresh_token":"r","expires_at":%d}`, time.Now().Unix()+int64(tc.ttl)), 0644))
			original, err := os.Stat(path)
			require.NoError(t, err)
			var refresh, attempts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/oauth2/token":
					refresh.Add(1)
					id, secret, ok := r.BasicAuth()
					assert.True(t, ok)
					assert.Equal(t, "client", id)
					assert.Equal(t, "secret", secret)
					assert.Equal(t, "refresh_token", r.FormValue("grant_type"))
					assert.Equal(t, "r", r.FormValue("refresh_token"))
					_, _ = fmt.Fprint(w, `{"refresh_token":"rotated","access_token":"new","expires_in":7200}`)
				case "/tweets":
					assert.Equal(t, "POST", r.Method)
					var payload map[string]string
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
					assert.Equal(t, "hello", payload["text"])
					attempts.Add(1)
					if tc.retry && r.Header.Get("Authorization") == "Bearer old" {
						w.WriteHeader(401)
						return
					}
					assert.Equal(t, "Bearer new", r.Header.Get("Authorization"))
					_, _ = fmt.Fprint(w, `{"data":{"id":"tweet"}}`)
				case "/users/me":
					assert.Equal(t, "Bearer new", r.Header.Get("Authorization"))
					_, _ = fmt.Fprint(w, `{"data":{"id":"1","username":"StrayClash"}}`)
				default:
					t.Error(r.URL.Path)
				}
			}))
			defer server.Close()
			x, _ := Clients(&config.Config{StrayXTokensPath: path, StrayXClientID: "client", StrayXClientSecret: "secret", StrayXUserID: "1"})
			x.base = server.URL
			id, err := x.CreateTweet(t.Context(), "hello")
			require.NoError(t, err)
			assert.Equal(t, "tweet", id)
			a, err := x.VerifyMe(t.Context())
			require.NoError(t, err)
			assert.Equal(t, "StrayClash", a.Username)
			assert.EqualValues(t, 1, refresh.Load())
			assert.Equal(t, tc.retry, attempts.Load() == 2)
			info, err := os.Stat(path)
			require.NoError(t, err)
			assert.False(t, os.SameFile(original, info))
			assert.Equal(t, os.FileMode(0600), info.Mode().Perm())
			raw, err := os.ReadFile(path)
			require.NoError(t, err)
			var tok tokens
			require.NoError(t, json.Unmarshal(raw, &tok))
			assert.Equal(t, "rotated", tok.Refresh)
			assert.Equal(t, 2*time.Hour, timestamp(tok.Expires).Sub(timestamp(tok.Obtained)))
		})
	}
}

func TestThreads(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.0/me":
			assert.Equal(t, "Bearer key", r.Header.Get("Authorization"))
			assert.Equal(t, "id,username", r.URL.Query().Get("fields"))
			_, _ = fmt.Fprint(w, `{"id":"7","username":"stray_clash"}`)
		case "/v1.0/7/threads":
			assert.Equal(t, "TEXT", r.FormValue("media_type"))
			assert.Equal(t, "текст", r.FormValue("text"))
			assert.Equal(t, "key", r.FormValue("access_token"))
			_, _ = fmt.Fprint(w, `{"id":"container"}`)
		case "/v1.0/7/threads_publish":
			assert.Equal(t, "container", r.FormValue("creation_id"))
			_, _ = fmt.Fprint(w, `{"id":"published"}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer server.Close()
	c := ThreadsClient{server.URL, "7", "key"}
	a, err := c.VerifyMe(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "stray_clash", a.Username)
	id, err := c.PublishText(t.Context(), "текст")
	require.NoError(t, err)
	assert.Equal(t, "published", id)
}
