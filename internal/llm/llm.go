// Package llm is a provider-neutral client for OpenAI-compatible APIs:
// OpenAI, xAI (Grok) and OpenRouter. Every purpose (classify, write, vision,
// insights) has an ordered list of "provider:model" routes; the first route
// that answers wins, so a second provider works as automatic fallback.
package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Errors returned by the client.
var (
	ErrBudgetExceeded = errors.New("daily LLM budget exceeded")
	ErrNotConfigured  = errors.New("no configured LLM route")
)

// Provider is one OpenAI-compatible endpoint.
type Provider struct {
	Name    string
	BaseURL string
	APIKey  string
}

// Route is "provider:model".
type Route struct {
	Provider string
	Model    string
}

// ParseRoute splits "provider:model". The model may contain "/" and ":".
func ParseRoute(s string) (Route, error) {
	i := strings.Index(s, ":")
	if i <= 0 || i == len(s)-1 {
		return Route{}, fmt.Errorf("bad route %q, want provider:model", s)
	}
	return Route{Provider: s[:i], Model: s[i+1:]}, nil
}

// Usage of one call, recorded for cost control.
type Usage struct {
	Purpose      string
	Provider     string
	Model        string
	InputTokens  int
	OutputTokens int
	Images       int
	CostUSD      float64
	OK           bool
	Error        string
}

// Recorder stores usage and reports today's spend.
type Recorder interface {
	Record(ctx context.Context, u Usage)
	SpentToday(ctx context.Context) (float64, error)
}

// Price per 1M tokens (and per image) in USD.
// ImageOutput is USD per 1M image-output tokens. OpenRouter's pricing.image_output
// is USD per token, so the table stores that number times 1e6, same as Input.
type Price struct {
	Input       float64 `json:"input"`
	Output      float64 `json:"output"`
	PerImage    float64 `json:"per_image"`
	ImageOutput float64 `json:"image_output,omitempty"`
}

// DefaultPrices are list prices read on 2026-12-08 (see docs/MODELS.md).
// Unknown models are charged with FallbackPrice so the budget stays safe.
var DefaultPrices = map[string]Price{
	"openai/gpt-6.1-terra":          {Input: 1.00, Output: 5.00},
	"gpt-6.1-terra":                 {Input: 1.00, Output: 5.00},
	"openai/gpt-6-luna":             {Input: 0.10, Output: 0.50},
	"gpt-6-luna":                    {Input: 0.10, Output: 0.50},
	"openai/gpt-6.2-sol":            {Input: 2.00, Output: 10.00},
	"gpt-6.2-sol":                   {Input: 2.00, Output: 10.00},
	"x-ai/grok-4.3":                 {Input: 1.25, Output: 2.50},
	"grok-4.3":                      {Input: 1.25, Output: 2.50},
	"x-ai/grok-4.7":                 {Input: 2.00, Output: 6.00},
	"grok-4.7":                      {Input: 2.00, Output: 6.00},
	"openai/text-embedding-3-small": {Input: 0.02},
	"text-embedding-3-small":        {Input: 0.02},
	"grok-imagine-image":            {PerImage: 0.02},
	"gpt-image-2":                   {PerImage: 0.08},
	// OpenRouter https://openrouter.ai/api/v1/models on 2026-12-15:
	// prompt 0.000008, completion 0.000015, image_output 0.00003 USD per token.
	"openai/gpt-5.4-image-2": {Input: 8.00, Output: 15.00, ImageOutput: 30.00},
}

// FallbackPrice is used for models missing in the price table.
var FallbackPrice = Price{Input: 3, Output: 15, PerImage: 0.1}

// Options configure the client.
type Options struct {
	Providers       []Provider
	Routes          map[string][]string // purpose -> routes
	EmbeddingRoute  string
	EmbeddingDims   int
	ImageRoute      string
	ReasoningEffort string
	Timeout         time.Duration
	DailyBudgetUSD  float64
	Prices          map[string]Price
	Recorder        Recorder
	// OnFailureStreak is called when a provider fails N times in a row.
	OnFailureStreak func(provider string, streak int, err error)
	HTTPClient      *http.Client
}

// Client talks to the configured providers.
type Client struct {
	opt       Options
	providers map[string]Provider
	routes    map[string][]Route
	http      *http.Client

	mu      sync.Mutex
	streaks map[string]int
}

// Purposes.
const (
	PurposeClassify = "classify"
	PurposeWrite    = "write"
	PurposeVision   = "vision"
	PurposeInsights = "insights"
	// PurposeThreads shortens an eDNews post. It uses the classifier route,
	// the cheapest chat model already configured.
	PurposeThreads = "threads"
)

// New builds a client. Routes whose provider has no API key are skipped.
func New(opt Options) (*Client, error) {
	c := &Client{
		opt:       opt,
		providers: map[string]Provider{},
		routes:    map[string][]Route{},
		streaks:   map[string]int{},
		http:      opt.HTTPClient,
	}
	if c.http == nil {
		c.http = &http.Client{Timeout: opt.Timeout}
	}
	if c.opt.Prices == nil {
		c.opt.Prices = DefaultPrices
	}
	for _, p := range opt.Providers {
		if p.APIKey != "" {
			c.providers[p.Name] = p
		}
	}
	for purpose, list := range opt.Routes {
		for _, s := range list {
			r, err := ParseRoute(s)
			if err != nil {
				return nil, err
			}
			if _, ok := c.providers[r.Provider]; ok {
				c.routes[purpose] = append(c.routes[purpose], r)
			}
		}
	}
	return c, nil
}

// Configured reports whether a purpose has at least one usable route.
func (c *Client) Configured(purpose string) bool { return len(c.routes[purpose]) > 0 }

// EmbeddingsConfigured reports whether embeddings are available.
func (c *Client) EmbeddingsConfigured() bool { return c.usable(c.opt.EmbeddingRoute) }

// ImagesConfigured reports whether image generation is available.
func (c *Client) ImagesConfigured() bool { return c.usable(c.opt.ImageRoute) }

func (c *Client) usable(route string) bool {
	if route == "" {
		return false
	}
	r, err := ParseRoute(route)
	if err != nil {
		return false
	}
	_, ok := c.providers[r.Provider]
	return ok
}

// Message is a chat message. Images are sent as data URLs for vision.
type Message struct {
	Role   string
	Text   string
	Images [][]byte
}

// ChatRequest is a JSON-mode chat completion.
type ChatRequest struct {
	Purpose     string
	System      string
	Messages    []Message
	Temperature float64
	MaxTokens   int
}

// ChatResult carries the raw JSON text and which route answered.
type ChatResult struct {
	Content string
	Route   Route
}

// ChatJSON runs the request on the purpose's routes until one succeeds and
// returns a JSON object string.
func (c *Client) ChatJSON(ctx context.Context, req ChatRequest) (ChatResult, error) {
	routes := c.routes[req.Purpose]
	if len(routes) == 0 {
		return ChatResult{}, fmt.Errorf("%w for %s", ErrNotConfigured, req.Purpose)
	}
	if err := c.checkBudget(ctx); err != nil {
		return ChatResult{}, err
	}
	var errs []error
	for _, r := range routes {
		content, err := c.chatOnce(ctx, r, req)
		if err == nil {
			if js, jerr := ExtractJSON(content); jerr == nil {
				return ChatResult{Content: js, Route: r}, nil
			} else {
				err = jerr
			}
		}
		errs = append(errs, fmt.Errorf("%s:%s: %w", r.Provider, r.Model, err))
		if ctx.Err() != nil {
			break
		}
	}
	return ChatResult{}, errors.Join(errs...)
}

type chatPayload struct {
	Model          string            `json:"model"`
	Messages       []json.RawMessage `json:"messages"`
	Temperature    *float64          `json:"temperature,omitempty"`
	MaxTokens      int               `json:"max_tokens,omitempty"`
	ResponseFormat map[string]string `json:"response_format,omitempty"`
	Reasoning      map[string]string `json:"reasoning,omitempty"`
	ReasoningEff   string            `json:"reasoning_effort,omitempty"`
}

func (c *Client) chatOnce(ctx context.Context, r Route, req ChatRequest) (string, error) {
	p := c.providers[r.Provider]
	payload := chatPayload{
		Model:          r.Model,
		ResponseFormat: map[string]string{"type": "json_object"},
		MaxTokens:      req.MaxTokens,
	}
	if req.Temperature > 0 {
		t := req.Temperature
		payload.Temperature = &t
	}
	if eff := c.opt.ReasoningEffort; eff != "" {
		switch p.Name {
		case "openrouter":
			payload.Reasoning = map[string]string{"effort": eff}
		case "openai":
			payload.ReasoningEff = eff
		}
	}
	if req.System != "" {
		payload.Messages = append(payload.Messages, mustJSON(map[string]string{"role": "system", "content": req.System}))
	}
	for _, m := range req.Messages {
		payload.Messages = append(payload.Messages, encodeMessage(m))
	}
	var resp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int     `json:"prompt_tokens"`
			CompletionTokens int     `json:"completion_tokens"`
			Cost             float64 `json:"cost"`
		} `json:"usage"`
	}
	err := c.post(ctx, p, "/chat/completions", payload, &resp)
	u := Usage{Purpose: req.Purpose, Provider: p.Name, Model: r.Model, OK: err == nil}
	if err == nil {
		u.InputTokens, u.OutputTokens = resp.Usage.PromptTokens, resp.Usage.CompletionTokens
		u.CostUSD = c.cost(r.Model, u.InputTokens, u.OutputTokens, 0)
		if resp.Usage.Cost > 0 {
			u.CostUSD = resp.Usage.Cost
		}
		if len(resp.Choices) == 0 || strings.TrimSpace(resp.Choices[0].Message.Content) == "" {
			err = errors.New("empty completion")
			u.OK = false
		}
	}
	c.track(ctx, u, err)
	if err != nil {
		return "", err
	}
	return resp.Choices[0].Message.Content, nil
}

func encodeMessage(m Message) json.RawMessage {
	if len(m.Images) == 0 {
		return mustJSON(map[string]string{"role": m.Role, "content": m.Text})
	}
	parts := []map[string]any{{"type": "text", "text": m.Text}}
	for _, img := range m.Images {
		url := "data:" + http.DetectContentType(img) + ";base64," + base64.StdEncoding.EncodeToString(img)
		parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": url}})
	}
	return mustJSON(map[string]any{"role": m.Role, "content": parts})
}

// Embed returns an embedding vector for text.
func (c *Client) Embed(ctx context.Context, text string) ([]float32, error) {
	if !c.EmbeddingsConfigured() {
		return nil, fmt.Errorf("%w for embeddings", ErrNotConfigured)
	}
	if err := c.checkBudget(ctx); err != nil {
		return nil, err
	}
	r, _ := ParseRoute(c.opt.EmbeddingRoute)
	p := c.providers[r.Provider]
	payload := map[string]any{"model": r.Model, "input": truncateRunes(text, 6000)}
	if c.opt.EmbeddingDims > 0 {
		payload["dimensions"] = c.opt.EmbeddingDims
	}
	var resp struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
		Usage struct {
			PromptTokens int `json:"prompt_tokens"`
		} `json:"usage"`
	}
	err := c.post(ctx, p, "/embeddings", payload, &resp)
	u := Usage{Purpose: "embed", Provider: p.Name, Model: r.Model, OK: err == nil}
	if err == nil {
		u.InputTokens = resp.Usage.PromptTokens
		u.CostUSD = c.cost(r.Model, u.InputTokens, 0, 0)
		if len(resp.Data) == 0 {
			err = errors.New("empty embedding")
		}
	}
	c.track(ctx, u, err)
	if err != nil {
		return nil, err
	}
	return resp.Data[0].Embedding, nil
}

// GenerateImage creates one image and returns its bytes.
func (c *Client) GenerateImage(ctx context.Context, prompt string) ([]byte, error) {
	if !c.ImagesConfigured() {
		return nil, fmt.Errorf("%w for images", ErrNotConfigured)
	}
	if err := c.checkBudget(ctx); err != nil {
		return nil, err
	}
	r, _ := ParseRoute(c.opt.ImageRoute)
	p := c.providers[r.Provider]
	payload := map[string]any{"model": r.Model, "prompt": prompt, "n": 1, "response_format": "b64_json"}
	if strings.HasPrefix(r.Model, "gpt-image") {
		delete(payload, "response_format") // gpt-image models always return b64
		payload["size"] = "1536x1024"
	}
	var resp struct {
		Data []struct {
			B64 string `json:"b64_json"`
			URL string `json:"url"`
		} `json:"data"`
		Usage imageUsage `json:"usage"`
	}
	err := c.post(ctx, p, "/images/generations", payload, &resp)
	promptTokens, textTokens, imageTokens := resp.Usage.parts()
	u := Usage{Purpose: "image", Provider: p.Name, Model: r.Model, Images: 1, InputTokens: promptTokens, OutputTokens: textTokens + imageTokens, OK: err == nil}
	var img []byte
	if err == nil {
		u.CostUSD = c.imageCost(r.Model, promptTokens, textTokens, imageTokens)
		switch {
		case len(resp.Data) == 0:
			err = errors.New("no image returned")
		case resp.Data[0].B64 != "":
			img, err = base64.StdEncoding.DecodeString(resp.Data[0].B64)
		case resp.Data[0].URL != "":
			img, err = c.download(ctx, resp.Data[0].URL)
		default:
			err = errors.New("empty image payload")
		}
	}
	c.track(ctx, u, err)
	return img, err
}

func (c *Client) download(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download image: status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 20<<20))
}

// HTTPError is a non-2xx answer from a provider.
type HTTPError struct {
	Status int
	Body   string
}

func (e *HTTPError) Error() string { return fmt.Sprintf("http %d: %s", e.Status, e.Body) }

func (c *Client) post(ctx context.Context, p Provider, path string, payload, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(p.BaseURL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.APIKey)
	req.Header.Set("Content-Type", "application/json")
	if p.Name == "openrouter" {
		req.Header.Set("X-Title", "eDiag Newsroom")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return &HTTPError{Status: resp.StatusCode, Body: truncateRunes(string(raw), 300)}
	}
	return json.Unmarshal(raw, out)
}

func (c *Client) cost(model string, in, out, images int) float64 {
	p, ok := c.opt.Prices[model]
	if !ok {
		p = FallbackPrice
	}
	return float64(in)/1e6*p.Input + float64(out)/1e6*p.Output + float64(images)*p.PerImage
}

// imageUsage is the usage object OpenAI-compatible image APIs return.
type imageUsage struct {
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	InputDetails     struct {
		TextTokens int `json:"text_tokens"`
	} `json:"input_tokens_details"`
	OutputDetails struct {
		ImageTokens int `json:"image_tokens"`
		TextTokens  int `json:"text_tokens"`
	} `json:"output_tokens_details"`
}

func (u imageUsage) parts() (prompt, text, image int) {
	prompt = u.InputTokens
	if prompt == 0 {
		prompt = u.PromptTokens
	}
	image = u.OutputDetails.ImageTokens
	text = u.OutputDetails.TextTokens
	if image == 0 && text == 0 {
		image = u.OutputTokens
		if image == 0 {
			image = u.CompletionTokens
		}
	}
	return prompt, text, image
}

// imageCost is what OpenRouter bills for one generated image.
// Token-priced models (ImageOutput per 1M image-output tokens) use the usage
// the provider returns. A missing usage on those models is not the $0.10
// fallback. Unknown models stay on FallbackPrice.PerImage.
func (c *Client) imageCost(model string, promptTokens, textTokens, imageTokens int) float64 {
	p, ok := c.opt.Prices[model]
	if !ok {
		return FallbackPrice.PerImage
	}
	if p.ImageOutput > 0 && (promptTokens > 0 || textTokens > 0 || imageTokens > 0) {
		return float64(promptTokens)/1e6*p.Input + float64(textTokens)/1e6*p.Output + float64(imageTokens)/1e6*p.ImageOutput
	}
	if p.PerImage > 0 {
		return p.PerImage
	}
	if p.ImageOutput > 0 {
		return 0
	}
	return FallbackPrice.PerImage
}

func (c *Client) checkBudget(ctx context.Context) error {
	if c.opt.DailyBudgetUSD <= 0 || c.opt.Recorder == nil {
		return nil
	}
	spent, err := c.opt.Recorder.SpentToday(ctx)
	if err != nil {
		return nil // never block work because accounting failed
	}
	if spent >= c.opt.DailyBudgetUSD {
		return fmt.Errorf("%w: spent $%.2f of $%.2f", ErrBudgetExceeded, spent, c.opt.DailyBudgetUSD)
	}
	return nil
}

func (c *Client) track(ctx context.Context, u Usage, err error) {
	if err != nil {
		u.OK = false
		u.Error = truncateRunes(err.Error(), 300)
	}
	if c.opt.Recorder != nil {
		c.opt.Recorder.Record(ctx, u)
	}
	c.mu.Lock()
	if err != nil {
		c.streaks[u.Provider]++
	} else {
		c.streaks[u.Provider] = 0
	}
	streak := c.streaks[u.Provider]
	c.mu.Unlock()
	if err != nil && c.opt.OnFailureStreak != nil && streak > 0 && streak%5 == 0 {
		c.opt.OnFailureStreak(u.Provider, streak, err)
	}
}

// ExtractJSON returns the first JSON object in s (models sometimes wrap it
// in code fences or add text around it).
func ExtractJSON(s string) (string, error) {
	s = strings.TrimSpace(s)
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start < 0 || end <= start {
		return "", errors.New("no JSON object in model output")
	}
	candidate := s[start : end+1]
	if !json.Valid([]byte(candidate)) {
		return "", errors.New("invalid JSON in model output")
	}
	return candidate, nil
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
