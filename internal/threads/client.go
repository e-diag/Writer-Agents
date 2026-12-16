package threads

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const defaultBaseURL = "https://graph.threads.net"

// Container is a Threads media container (TEXT or IMAGE).
type Container struct {
	MediaType string
	Text      string
	ImageURL  string
}

// Client calls the official Threads API.
// The access token is sent as a form or query parameter and is never logged.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// APIError is a non-2xx answer. Message is already redacted.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("threads: http %d: %s", e.Status, e.Message)
}

// Temporary reports whether the call is worth retrying.
func (e *APIError) Temporary() bool {
	return e.Status == http.StatusTooManyRequests || e.Status >= 500
}

func (c *Client) base() string {
	if c != nil && c.BaseURL != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	return defaultBaseURL
}

func (c *Client) http() *http.Client {
	if c != nil && c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// CreateContainer opens a text or image container and returns its creation id.
func (c *Client) CreateContainer(ctx context.Context, userID, token string, in Container) (string, error) {
	switch in.MediaType {
	case "TEXT":
	case "IMAGE":
		if strings.TrimSpace(in.ImageURL) == "" {
			return "", fmt.Errorf("threads: image_url is required for IMAGE")
		}
	default:
		return "", fmt.Errorf("threads: unsupported media_type %q", in.MediaType)
	}
	form := url.Values{}
	form.Set("media_type", in.MediaType)
	form.Set("text", in.Text)
	if in.MediaType == "IMAGE" {
		form.Set("image_url", in.ImageURL)
	}
	form.Set("access_token", token)
	var out idResponse
	path := "/v1.0/" + url.PathEscape(userID) + "/threads"
	if err := c.postForm(ctx, path, form, token, &out); err != nil {
		return "", err
	}
	if out.ID == "" {
		return "", fmt.Errorf("threads: empty creation id")
	}
	return string(out.ID), nil
}

// Publish turns a creation id into a live media id.
func (c *Client) Publish(ctx context.Context, userID, token, creationID string) (string, error) {
	form := url.Values{}
	form.Set("creation_id", creationID)
	form.Set("access_token", token)
	var out idResponse
	path := "/v1.0/" + url.PathEscape(userID) + "/threads_publish"
	if err := c.postForm(ctx, path, form, token, &out); err != nil {
		return "", err
	}
	if out.ID == "" {
		return "", fmt.Errorf("threads: empty media id")
	}
	return string(out.ID), nil
}

// Permalink reads the public URL of a published media object.
// A failure here does not mean the post failed: the media id is already live.
func (c *Client) Permalink(ctx context.Context, token, mediaID string) (string, error) {
	q := url.Values{}
	q.Set("fields", "permalink")
	q.Set("access_token", token)
	endpoint := c.base() + "/v1.0/" + url.PathEscape(mediaID) + "?" + q.Encode()
	var out struct {
		Permalink string `json:"permalink"`
	}
	if err := c.do(ctx, http.MethodGet, endpoint, "", "", token, &out); err != nil {
		return "", err
	}
	return out.Permalink, nil
}

// Refresh exchanges a long-lived token for a new one.
// GET https://graph.threads.net/refresh_access_token?grant_type=th_refresh_token&access_token=...
func (c *Client) Refresh(ctx context.Context, token string) (newToken string, expiresIn int, err error) {
	q := url.Values{}
	q.Set("grant_type", "th_refresh_token")
	q.Set("access_token", token)
	endpoint := c.base() + "/refresh_access_token?" + q.Encode()
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := c.do(ctx, http.MethodGet, endpoint, "", "", token, &out); err != nil {
		return "", 0, err
	}
	if out.AccessToken == "" {
		return "", 0, fmt.Errorf("threads: refresh returned an empty token")
	}
	return out.AccessToken, out.ExpiresIn, nil
}

func (c *Client) postForm(ctx context.Context, path string, form url.Values, token string, out any) error {
	return c.do(ctx, http.MethodPost, c.base()+path, form.Encode(), "application/x-www-form-urlencoded", token, out)
}

type idResponse struct {
	ID idField `json:"id"`
}

// idField accepts either a JSON string or a JSON number.
type idField string

func (f *idField) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = idField(s)
		return nil
	}
	*f = idField(string(b))
	return nil
}

func (c *Client) do(ctx context.Context, method, endpoint, body, contentType, token string, out any) error {
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, rdr)
	if err != nil {
		return fmt.Errorf("threads: %s", Redact(err.Error(), token))
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return fmt.Errorf("threads: %s", Redact(err.Error(), token))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("threads: read body: %s", Redact(err.Error(), token))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &APIError{Status: resp.StatusCode, Message: Redact(apiMessage(raw), token)}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("threads: bad json: %s", Redact(err.Error(), token))
	}
	return nil
}

func apiMessage(raw []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &e) == nil {
		if e.Error.Message != "" {
			return e.Error.Message
		}
		if e.Message != "" {
			return e.Message
		}
	}
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return "empty error body"
	}
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

var tokenParam = regexp.MustCompile(`access_token=[^&\s"]+`)

// Redact removes token values from a string before it is logged or stored.
func Redact(s, secret string) string {
	if secret != "" {
		s = strings.ReplaceAll(s, secret, "[redacted]")
	}
	return tokenParam.ReplaceAllString(s, "access_token=[redacted]")
}
