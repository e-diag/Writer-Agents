package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/timofey/newsroom/internal/api"
	"github.com/timofey/newsroom/internal/config"
	"github.com/timofey/newsroom/internal/editorial"
	"github.com/timofey/newsroom/internal/ingest"
	"github.com/timofey/newsroom/internal/ops"
	"github.com/timofey/newsroom/internal/publisher"
	"github.com/timofey/newsroom/internal/testdb"
)

type sink struct{ keys []string }

func (s *sink) Raise(_ context.Context, key, _, _ string) { s.keys = append(s.keys, key) }

func TestAPI(t *testing.T) {
	pool := testdb.Open(t)
	ctx := context.Background()
	profiles, err := editorial.LoadProfiles("", "Europe/Moscow")
	require.NoError(t, err)
	require.NoError(t, publisher.SyncChannels(ctx, pool, profiles))
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := &config.Config{MediaDir: t.TempDir(), Timezone: "Europe/Moscow", CollectorStaleAfter: 10 * time.Minute, SilenceAlertAfter: 24 * time.Hour}
	alerts := &sink{}
	o := &ops.Ops{Pool: pool, Cfg: cfg, Profiles: profiles, Alerts: alerts, Log: log}
	srv := &api.Server{
		Pool: pool, Ingest: &ingest.Service{Pool: pool, MediaDir: cfg.MediaDir}, Ops: o, Profiles: profiles,
		APIToken: "admin-token", IngestToken: "ingest-token", Log: log,
	}
	h := srv.Handler()

	do := func(method, path, token string, body any) *httptest.ResponseRecorder {
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, path, r)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	assert.Equal(t, 200, do("GET", "/healthz", "", nil).Code)
	assert.Equal(t, 200, do("GET", "/readyz", "", nil).Code)
	assert.Equal(t, 401, do("GET", "/api/status", "", nil).Code)
	assert.Equal(t, 401, do("GET", "/api/status", "ingest-token", nil).Code, "ingest token is not an admin token")
	assert.Equal(t, 401, do("POST", "/internal/v1/signals", "admin-token", map[string]any{}).Code)

	w := do("PUT", "/internal/v1/sources/telegram", "ingest-token", map[string]any{
		"origin": "folder:News", "sources": []map[string]string{{"external_id": "-1001", "username": "technews", "title": "Tech"}},
	})
	require.Equal(t, 200, w.Code, w.Body.String())
	w = do("POST", "/internal/v1/signals", "ingest-token", map[string]any{
		"source": map[string]string{"kind": "telegram", "external_id": "-1001"}, "message_id": "1", "text": "Новость про новый смартфон и его цену в рублях",
	})
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"accepted":true`)
	w = do("POST", "/internal/v1/signals", "ingest-token", map[string]any{"text": "без источника"})
	assert.Equal(t, 400, w.Code)

	w = do("POST", "/internal/v1/heartbeat", "ingest-token", map[string]any{"collector": "telegram", "status": "auth_required", "folder_found": true, "sources": 1})
	require.Equal(t, 200, w.Code)
	o.Check(ctx)
	assert.Contains(t, alerts.keys, "collector-auth")

	w = do("POST", "/api/channels/edtech/pause", "admin-token", nil)
	require.Equal(t, 200, w.Code, w.Body.String())
	w = do("GET", "/api/status", "admin-token", nil)
	require.Equal(t, 200, w.Code)
	var st ops.Status
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &st))
	assert.Equal(t, 1, st.Sources)
	paused := map[string]bool{}
	for _, c := range st.Channels {
		paused[c.ID] = c.Paused
	}
	assert.True(t, paused["edtech"])
	assert.False(t, paused["ednews"])
	assert.Equal(t, 404, do("POST", "/api/channels/nope/pause", "admin-token", nil).Code)

	closed := &api.Server{Pool: pool, Log: log}
	req := httptest.NewRequest("GET", "/api/status", nil)
	rw := httptest.NewRecorder()
	closed.Handler().ServeHTTP(rw, req)
	assert.Equal(t, http.StatusServiceUnavailable, rw.Code, "API without a token is disabled, not open")
}
