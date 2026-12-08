package openrouter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/timofey/newsroom/internal/application/ports"
	"github.com/timofey/newsroom/pkg/config"
)

type Client struct {
	cfg        *config.Config
	httpClient *http.Client
}

func NewClient(cfg *config.Config) *Client {
	return &Client{
		cfg: cfg,
		httpClient: &http.Client{
			Timeout: cfg.AIRequestTimeout,
		},
	}
}

func (c *Client) Embed(ctx context.Context, text string) ([]float32, error) {
	body := map[string]any{
		"model": c.cfg.OpenRouterEmbeddingModel,
		"input": text,
	}
	var resp struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := c.post(ctx, "/embeddings", body, &resp); err != nil {
		return nil, err
	}
	if len(resp.Data) == 0 {
		return nil, fmt.Errorf("empty embedding response")
	}
	return resp.Data[0].Embedding, nil
}

func (c *Client) CompleteJSON(ctx context.Context, req ports.AIRequest) (string, error) {
	model := c.modelForProfile(req.Profile)
	temp := req.Temperature
	if temp == 0 {
		temp = 0.2
	}

	system := req.SystemPrompt
	if req.JSONSchemaHint != "" {
		system += "\n\nRespond ONLY with valid JSON matching this schema:\n" + req.JSONSchemaHint
	}

	body := map[string]any{
		"model": model,
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": req.UserPrompt},
		},
		"temperature":    temp,
		"response_format": map[string]string{"type": "json_object"},
	}

	var resp chatResponse
	if err := c.post(ctx, "/chat/completions", body, &resp); err != nil {
		return "", err
	}
	if len(resp.Choices) == 0 {
		return "", fmt.Errorf("empty completion response")
	}
	content := strings.TrimSpace(resp.Choices[0].Message.Content)
	return content, nil
}

func (c *Client) modelForProfile(p ports.AgentProfile) string {
	switch p {
	case ports.AgentEditor:
		return c.cfg.OpenRouterCreativeModel
	case ports.AgentDuplicate, ports.AgentPublisher:
		return c.cfg.OpenRouterFastModel
	default:
		return c.cfg.OpenRouterDefaultModel
	}
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

func (c *Client) post(ctx context.Context, path string, body any, dest any) error {
	if c.cfg.OpenRouterAPIKey == "" {
		return fmt.Errorf("OPENROUTER_API_KEY is not configured")
	}

	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.OpenRouterBaseURL+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.cfg.OpenRouterAPIKey)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("openrouter %s: %s", resp.Status, string(respBody))
	}
	return json.Unmarshal(respBody, dest)
}

var _ ports.AIOrchestrator = (*Client)(nil)
