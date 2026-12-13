// Package xsource is an optional news source that polls X (Twitter) API v2.
// It is disabled unless X_ENABLED=true and X_BEARER_TOKEN is set. Accounts
// come from X_USERNAMES and/or the members' posts of list X_LIST_ID. Posts go
// through the same ingest path as Telegram posts.
package xsource

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/timofey/newsroom/internal/ingest"
	"github.com/timofey/newsroom/internal/pipeline"
)

// Origin of X sources configured by username.
const Origin = "config:x"

// Collector polls X.
type Collector struct {
	Pool      *pgxpool.Pool
	Ingest    *ingest.Service
	Token     string
	Base      string
	Usernames []string
	ListID    string
	Interval  time.Duration
	MediaDir  string
	Log       *slog.Logger
	HTTP      *http.Client
}

// Run polls until ctx is cancelled.
func (c *Collector) Run(ctx context.Context) {
	if c.HTTP == nil {
		c.HTTP = &http.Client{Timeout: 30 * time.Second}
	}
	t := time.NewTicker(c.Interval)
	defer t.Stop()
	for {
		if err := c.Poll(ctx); err != nil && ctx.Err() == nil {
			c.Log.Warn("x poll", "err", err)
			_ = c.Ingest.SaveHeartbeat(ctx, ingest.Heartbeat{Collector: "x", Status: "error", Error: err.Error(), FolderFound: true})
		} else if ctx.Err() == nil {
			_ = c.Ingest.SaveHeartbeat(ctx, ingest.Heartbeat{Collector: "x", Status: "ok", FolderFound: true, LastMessageAt: time.Now()})
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

type user struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Name     string `json:"name"`
}

type tweet struct {
	ID          string                 `json:"id"`
	Text        string                 `json:"text"`
	AuthorID    string                 `json:"author_id"`
	CreatedAt   time.Time              `json:"created_at"`
	NoteTweet   *struct{ Text string } `json:"note_tweet"`
	Attachments *struct {
		MediaKeys []string `json:"media_keys"`
	} `json:"attachments"`
}

type media struct {
	Key  string `json:"media_key"`
	Type string `json:"type"`
	URL  string `json:"url"`
}

type timeline struct {
	Data     []tweet `json:"data"`
	Includes struct {
		Users []user  `json:"users"`
		Media []media `json:"media"`
	} `json:"includes"`
	Meta struct {
		NewestID string `json:"newest_id"`
	} `json:"meta"`
}

// Poll fetches new posts once.
func (c *Collector) Poll(ctx context.Context) error {
	var errs []error
	if len(c.Usernames) > 0 {
		users, err := c.lookupUsers(ctx)
		if err != nil {
			return err
		}
		refs := make([]ingest.SourceRef, 0, len(users))
		for _, u := range users {
			refs = append(refs, ingest.SourceRef{Kind: "x", ExternalID: u.ID, Username: u.Username, Title: u.Name})
		}
		if _, err := c.Ingest.Sync(ctx, "x", Origin, refs); err != nil {
			return err
		}
		for _, u := range users {
			if err := c.pollPath(ctx, "/users/"+u.ID+"/tweets", "user:"+u.ID, map[string]user{u.ID: u}); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if c.ListID != "" {
		if err := c.pollPath(ctx, "/lists/"+c.ListID+"/tweets", "list:"+c.ListID, nil); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (c *Collector) lookupUsers(ctx context.Context) ([]user, error) {
	q := url.Values{"usernames": {strings.Join(c.Usernames, ",")}}
	var resp struct {
		Data []user `json:"data"`
	}
	err := c.get(ctx, "/users/by", q, &resp)
	return resp.Data, err
}

func (c *Collector) pollPath(ctx context.Context, path, cursorKey string, known map[string]user) error {
	q := url.Values{
		"max_results":  {"20"},
		"tweet.fields": {"created_at,author_id,attachments,note_tweet"},
		"expansions":   {"author_id,attachments.media_keys"},
		"user.fields":  {"username,name"},
		"media.fields": {"url,type"},
	}
	since := c.cursor(ctx, cursorKey)
	if strings.HasPrefix(path, "/users/") {
		q.Set("exclude", "retweets,replies")
		if since != "" {
			q.Set("since_id", since)
		}
	}
	var tl timeline
	if err := c.get(ctx, path, q, &tl); err != nil {
		return err
	}
	users := map[string]user{}
	for k, v := range known {
		users[k] = v
	}
	for _, u := range tl.Includes.Users {
		users[u.ID] = u
	}
	mediaByKey := map[string]media{}
	for _, m := range tl.Includes.Media {
		mediaByKey[m.Key] = m
	}
	for _, tw := range tl.Data {
		if since != "" && !newer(tw.ID, since) {
			continue
		}
		u := users[tw.AuthorID]
		if known == nil {
			// List mode: authors become sources on first sight.
			if err := c.ensureSource(ctx, u); err != nil {
				return err
			}
		}
		text := tw.Text
		if tw.NoteTweet != nil && tw.NoteTweet.Text != "" {
			text = tw.NoteTweet.Text
		}
		sig := ingest.Signal{
			Source:    ingest.SourceRef{Kind: "x", ExternalID: tw.AuthorID, Username: u.Username, Title: u.Name},
			MessageID: tw.ID,
			Text:      text,
			URL:       fmt.Sprintf("https://x.com/%s/status/%s", u.Username, tw.ID),
			PostedAt:  tw.CreatedAt,
		}
		if tw.Attachments != nil {
			for i, k := range tw.Attachments.MediaKeys {
				m := mediaByKey[k]
				if m.Type != "photo" || m.URL == "" {
					continue
				}
				if path, size, err := c.download(ctx, m.URL, fmt.Sprintf("%s_%d", tw.ID, i)); err == nil {
					sig.Media = append(sig.Media, pipeline.MediaItem{Kind: "photo", Path: path, SizeBytes: size})
				}
			}
		}
		if _, err := c.Ingest.Ingest(ctx, sig); err != nil {
			return err
		}
	}
	if tl.Meta.NewestID != "" {
		return c.setCursor(ctx, cursorKey, tl.Meta.NewestID)
	}
	return nil
}

// newer compares numeric snowflake ids given as strings.
func newer(a, b string) bool {
	if len(a) != len(b) {
		return len(a) > len(b)
	}
	return a > b
}

func (c *Collector) ensureSource(ctx context.Context, u user) error {
	if u.ID == "" {
		return nil
	}
	_, err := c.Pool.Exec(ctx, `INSERT INTO sources (kind, external_id, username, title, origin) VALUES ('x',$1,$2,$3,'x:list') ON CONFLICT (kind, external_id) DO NOTHING`, u.ID, u.Username, u.Name)
	return err
}

func (c *Collector) cursor(ctx context.Context, key string) string {
	var raw []byte
	if err := c.Pool.QueryRow(ctx, `SELECT value FROM kv WHERE key=$1`, "x_since:"+key).Scan(&raw); err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			c.Log.Warn("read x cursor", "err", err)
		}
		return ""
	}
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

func (c *Collector) setCursor(ctx context.Context, key, id string) error {
	raw, _ := json.Marshal(id)
	_, err := c.Pool.Exec(ctx, `INSERT INTO kv (key, value) VALUES ($1,$2) ON CONFLICT (key) DO UPDATE SET value=$2, updated_at=now()`, "x_since:"+key, raw)
	return err
}

func (c *Collector) get(ctx context.Context, path string, q url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.Base, "/")+path+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("x api %s: status %d: %.200s", path, resp.StatusCode, body)
	}
	return json.Unmarshal(body, out)
}

func (c *Collector) download(ctx context.Context, rawURL, name string) (string, int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", 0, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("status %d", resp.StatusCode)
	}
	dir := filepath.Join(c.MediaDir, "x")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", 0, err
	}
	path := filepath.Join(dir, name+".jpg")
	f, err := os.Create(path)
	if err != nil {
		return "", 0, err
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, 10<<20))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return path, n, err
}
