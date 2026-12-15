package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type memRecorder struct {
	mu    sync.Mutex
	items []Usage
	spent float64
}

func (m *memRecorder) Record(_ context.Context, u Usage) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.items = append(m.items, u)
	m.spent += u.CostUSD
}

func (m *memRecorder) SpentToday(context.Context) (float64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.spent, nil
}

func chatServer(t *testing.T, status int, content string, seen *[]map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer key", r.Header.Get("Authorization"))
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if seen != nil {
			*seen = append(*seen, body)
		}
		w.WriteHeader(status)
		switch r.URL.Path {
		case "/chat/completions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{"content": content}}},
				"usage":   map[string]any{"prompt_tokens": 1000, "completion_tokens": 200},
			})
		case "/embeddings":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"embedding": []float32{0.1, 0.2}}}, "usage": map[string]any{"prompt_tokens": 10}})
		case "/images/generations":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": base64.StdEncoding.EncodeToString([]byte("PNGDATA"))}}})
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestParseRoute(t *testing.T) {
	r, err := ParseRoute("openrouter:openai/gpt-6.1-terra")
	require.NoError(t, err)
	assert.Equal(t, Route{Provider: "openrouter", Model: "openai/gpt-6.1-terra"}, r)
	_, err = ParseRoute("gpt")
	assert.Error(t, err)
}

func TestExtractJSON(t *testing.T) {
	js, err := ExtractJSON("```json\n{\"text\": \"привет\"}\n```")
	require.NoError(t, err)
	assert.Equal(t, `{"text": "привет"}`, js)
	_, err = ExtractJSON("нет json")
	assert.Error(t, err)
	_, err = ExtractJSON("{broken")
	assert.Error(t, err)
}

func TestChatFallbackAndUsage(t *testing.T) {
	var seenA, seenB []map[string]any
	bad := chatServer(t, 500, "", &seenA)
	good := chatServer(t, 200, "Вот ответ: {\"ok\": true}", &seenB)
	rec := &memRecorder{}
	var streakCalls int
	c, err := New(Options{
		Providers: []Provider{
			{Name: "openrouter", BaseURL: bad.URL, APIKey: "key"},
			{Name: "xai", BaseURL: good.URL, APIKey: "key"},
			{Name: "openai", BaseURL: good.URL}, // no key: ignored
		},
		Routes:          map[string][]string{PurposeWrite: {"openrouter:openai/gpt-6.1-terra", "openai:gpt-6.1-terra", "xai:grok-4.3"}},
		ReasoningEffort: "low",
		Recorder:        rec,
		OnFailureStreak: func(string, int, error) { streakCalls++ },
	})
	require.NoError(t, err)
	assert.True(t, c.Configured(PurposeWrite))
	assert.False(t, c.Configured(PurposeClassify))

	res, err := c.ChatJSON(context.Background(), ChatRequest{Purpose: PurposeWrite, System: "sys", Messages: []Message{{Role: "user", Text: "hi", Images: [][]byte{[]byte("\x89PNG\r\n\x1a\n")}}}})
	require.NoError(t, err)
	assert.Equal(t, `{"ok": true}`, res.Content)
	assert.Equal(t, "xai", res.Route.Provider)

	require.Len(t, seenA, 1)
	assert.Equal(t, map[string]any{"effort": "low"}, seenA[0]["reasoning"], "openrouter gets reasoning object")
	require.Len(t, seenB, 1)
	assert.Nil(t, seenB[0]["reasoning_effort"], "xai does not get reasoning_effort")
	msgs := seenB[0]["messages"].([]any)
	user := msgs[1].(map[string]any)["content"].([]any)
	img := user[1].(map[string]any)["image_url"].(map[string]any)["url"].(string)
	assert.Contains(t, img, "data:image/png;base64,")

	require.Len(t, rec.items, 2)
	assert.False(t, rec.items[0].OK)
	assert.True(t, rec.items[1].OK)
	assert.InDelta(t, 1000/1e6*1.25+200/1e6*2.5, rec.items[1].CostUSD, 1e-9)

	_, err = c.ChatJSON(context.Background(), ChatRequest{Purpose: PurposeClassify})
	assert.ErrorIs(t, err, ErrNotConfigured)
	assert.Equal(t, 0, streakCalls)
}

func TestFailureStreakAlert(t *testing.T) {
	bad := chatServer(t, 503, "", nil)
	var calls []int
	c, err := New(Options{
		Providers:       []Provider{{Name: "openai", BaseURL: bad.URL, APIKey: "key"}},
		Routes:          map[string][]string{PurposeClassify: {"openai:gpt-6-luna"}},
		OnFailureStreak: func(_ string, n int, _ error) { calls = append(calls, n) },
	})
	require.NoError(t, err)
	for range 5 {
		_, err := c.ChatJSON(context.Background(), ChatRequest{Purpose: PurposeClassify})
		var he *HTTPError
		require.True(t, errors.As(err, &he))
		assert.Equal(t, 503, he.Status)
	}
	assert.Equal(t, []int{5}, calls)
}

func TestBudget(t *testing.T) {
	good := chatServer(t, 200, `{"a":1}`, nil)
	rec := &memRecorder{spent: 3.5}
	c, err := New(Options{
		Providers:      []Provider{{Name: "openai", BaseURL: good.URL, APIKey: "key"}},
		Routes:         map[string][]string{PurposeClassify: {"openai:gpt-6-luna"}},
		EmbeddingRoute: "openai:text-embedding-3-small",
		DailyBudgetUSD: 3,
		Recorder:       rec,
	})
	require.NoError(t, err)
	_, err = c.ChatJSON(context.Background(), ChatRequest{Purpose: PurposeClassify})
	assert.ErrorIs(t, err, ErrBudgetExceeded)
	_, err = c.Embed(context.Background(), "x")
	assert.ErrorIs(t, err, ErrBudgetExceeded)
}

func TestEmbedAndImage(t *testing.T) {
	good := chatServer(t, 200, "", nil)
	c, err := New(Options{
		Providers:      []Provider{{Name: "xai", BaseURL: good.URL, APIKey: "key"}, {Name: "openrouter", BaseURL: good.URL, APIKey: "key"}},
		EmbeddingRoute: "openrouter:openai/text-embedding-3-small",
		EmbeddingDims:  2,
		ImageRoute:     "xai:grok-imagine-image",
	})
	require.NoError(t, err)
	vec, err := c.Embed(context.Background(), "текст")
	require.NoError(t, err)
	assert.Equal(t, []float32{0.1, 0.2}, vec)
	img, err := c.GenerateImage(context.Background(), "prompt")
	require.NoError(t, err)
	assert.Equal(t, []byte("PNGDATA"), img)

	none, _ := New(Options{})
	assert.False(t, none.EmbeddingsConfigured())
	_, err = none.GenerateImage(context.Background(), "p")
	assert.ErrorIs(t, err, ErrNotConfigured)
}

func TestGPT54Image2Price(t *testing.T) {
	p, ok := DefaultPrices["openai/gpt-5.4-image-2"]
	require.True(t, ok)
	// openrouter.ai/api/v1/models on 2026-12-15: prompt 0.000008, completion 0.000015,
	// image_output 0.00003 USD per token.
	assert.Equal(t, 8.0, p.Input)
	assert.Equal(t, 15.0, p.Output)
	assert.Equal(t, 30.0, p.ImageOutput)

	c, err := New(Options{Prices: DefaultPrices})
	require.NoError(t, err)
	assert.InDelta(t, FallbackPrice.PerImage, c.imageCost("missing/model", 20, 0, 521), 1e-9)
	want := 20.0/1e6*8 + 521.0/1e6*30
	assert.InDelta(t, want, c.imageCost("openai/gpt-5.4-image-2", 20, 0, 521), 1e-12)
	assert.Less(t, want, 0.02, "a normal image is not the $0.10 fallback")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/images/generations", r.URL.Path)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []any{map[string]any{"b64_json": base64.StdEncoding.EncodeToString([]byte("PNGDATA"))}},
			"usage": map[string]any{
				"input_tokens":  20,
				"output_tokens": 521,
				"output_tokens_details": map[string]any{
					"image_tokens": 521,
					"text_tokens":  0,
				},
			},
		})
	}))
	t.Cleanup(srv.Close)
	rec := &memRecorder{}
	c, err = New(Options{
		Providers:  []Provider{{Name: "openrouter", BaseURL: srv.URL, APIKey: "key"}},
		ImageRoute: "openrouter:openai/gpt-5.4-image-2",
		Prices:     DefaultPrices,
		Recorder:   rec,
	})
	require.NoError(t, err)
	img, err := c.GenerateImage(context.Background(), "editorial illustration")
	require.NoError(t, err)
	assert.Equal(t, []byte("PNGDATA"), img)
	require.Len(t, rec.items, 1)
	assert.InDelta(t, want, rec.items[0].CostUSD, 1e-12)
	assert.NotEqual(t, 0.10, rec.items[0].CostUSD)
}
