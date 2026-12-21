package strayclash

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/timofey/newsroom/internal/config"
	"github.com/timofey/newsroom/internal/llm"
	"github.com/timofey/newsroom/internal/telegram"
	"github.com/timofey/newsroom/internal/testdb"
)

const art = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1080 1080"><circle cx="540" cy="540" r="200" fill="#abc"/></svg>`

func TestContentRules(t *testing.T) {
	for _, bad := range []string{"", "а — б", "a–b", "a…", "a/b", "Не одно, а другое", "что?", "go？", strings.Repeat("a", 276)} {
		assert.Error(t, validate(bad, "x", "hard_verdict"), bad)
	}
	assert.NoError(t, validate("See https://example.org/a/b", "x", "hard_verdict"))
	assert.Error(t, validate("play", "x", "meta_league_diary"))
	assert.NoError(t, validate("play @strayclash_bot", "x", "meta_league_diary"))
	assert.NoError(t, validate(strings.Repeat("я", 480), "threads", "visual_puzzle"))
	assert.Error(t, validate(strings.Repeat("я", 481), "threads", "visual_puzzle"))
	for _, bad := range []string{`<svg onload="bad"/>`, `<svg><script/></svg>`, `<svg><image href="file:///tmp/x"/></svg>`, `<svg fill="url(x)"/>`, `<!DOCTYPE svg><svg/>`, `<svg>`} {
		_, err := sanitizeSVG(bad)
		assert.Error(t, err)
	}
	_, err := sanitizeSVG(art)
	require.NoError(t, err)
	t.Setenv("PATH", t.TempDir())
	path, err := render(t.Context(), t.TempDir(), art)
	require.NoError(t, err)
	assert.Empty(t, path)
}

func TestAstraOnly(t *testing.T) {
	s := Service{cfg: &config.Config{StrayModel: "openrouter:other"}}
	_, err := s.generate(t.Context(), time.Now())
	require.ErrorContains(t, err, "Astra")
}

func TestPlanAndApproval(t *testing.T) {
	ctx := t.Context()
	pool := testdb.Open(t)
	dir := t.TempDir()
	cfg := &config.Config{MediaDir: dir, Timezone: "Europe/Moscow", AlertChatID: 42, AdminUserIDs: []int64{7}, StrayKnowledgePath: filepath.Join(dir, "guide"), StrayModel: config.StrayAstra, StrayXTokensPath: filepath.Join(dir, "token"), StrayXUserID: "100"}
	require.NoError(t, os.WriteFile(cfg.StrayKnowledgePath, []byte("canon test"), 0600))
	require.NoError(t, os.WriteFile(cfg.StrayXTokensPath, []byte(`{"access_token":"a","expires_in":7200}`), 0600))
	var generations, messages, tweets atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chat/completions":
			generations.Add(1)
			var payload struct {
				Model    string
				Messages json.RawMessage
			}
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
			assert.Equal(t, "openai/gpt-6.3-astra", payload.Model)
			assert.Contains(t, string(payload.Messages), "canon test")
			posts := make([]map[string]string, 6)
			for i := range posts {
				text := "play @strayclash_bot"
				if i%2 == 1 {
					text = "Играй @strayclash_bot"
				}
				posts[i] = map[string]string{"text": text, "svg": art}
			}
			content, _ := json.Marshal(map[string]any{"posts": posts})
			_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, content)
		case "/botfake/sendPhoto", "/botfake/sendMessage":
			if r.URL.Path == "/botfake/sendPhoto" {
				assert.Contains(t, r.FormValue("reply_markup"), "stray:edit:")
			}
			_, _ = fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d}}`, messages.Add(1))
		case "/users/me":
			_, _ = fmt.Fprint(w, `{"data":{"id":"100"}}`)
		case "/tweets":
			tweets.Add(1)
			var payload map[string]string
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
			assert.Equal(t, "edited @strayclash_bot", payload["text"])
			_, _ = fmt.Fprint(w, `{"data":{"id":"live"}}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	model, err := llm.New(llm.Options{Providers: []llm.Provider{{Name: "openrouter", BaseURL: server.URL, APIKey: "test"}}, Routes: map[string][]string{"stray": {config.StrayAstra}}})
	require.NoError(t, err)
	s, err := New(cfg, pool, telegram.New("fake", server.URL), model)
	require.NoError(t, err)
	s.x.base = server.URL
	for range 2 {
		require.NoError(t, s.Plan(ctx, "2020-03-01"))
	}
	assert.EqualValues(t, 1, generations.Load())
	assert.EqualValues(t, 6, messages.Load())
	assert.Contains(t, s.Status(ctx), "проверке 6")
	assert.Equal(t, "Нет доступа", s.Callback(ctx, 8, 42, 1, "stray:approve:1"))
	assert.Equal(t, "Нет доступа", s.Callback(ctx, 7, 43, 1, "stray:approve:1"))
	assert.Equal(t, "rejected", s.Callback(ctx, 7, 42, 2, "stray:reject:2"))
	assert.Equal(t, "Черновик устарел", s.Callback(ctx, 7, 42, 2, "stray:approve:2"))
	assert.Contains(t, s.Callback(ctx, 7, 42, 1, "stray:edit:1"), "Ответьте")
	assert.Contains(t, s.Reply(ctx, 7, 42, 1, "bad…"), "Проверьте")
	assert.Equal(t, "Черновик обновлён", s.Reply(ctx, 7, 42, 1, "edited @strayclash_bot"))
	assert.Equal(t, "Черновик устарел", s.Callback(ctx, 7, 42, 1, "stray:approve:1"))
	_, err = pool.Exec(ctx, `UPDATE stray_posts SET status='approved',scheduled_at=now()+interval '1 day' WHERE id=3`)
	require.NoError(t, err)
	require.NoError(t, s.publishDue(ctx))
	assert.Zero(t, tweets.Load())
	assert.Equal(t, "approved", s.Callback(ctx, 7, 42, 7, "stray:approve:1"))
	for range 2 {
		require.NoError(t, s.publishDue(ctx))
	}
	assert.EqualValues(t, 1, tweets.Load())
	assert.Contains(t, s.Status(ctx), "Опубликовано 1")
}
