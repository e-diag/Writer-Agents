package strayclash

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/timofey/newsroom/internal/config"
)

type Account struct{ ID, Username string }
type XClient struct {
	cfg  *config.Config
	base string
}

var tokenLock sync.Mutex
var transport = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type tokens struct {
	Access   string          `json:"access_token"`
	Refresh  string          `json:"refresh_token"`
	Lifetime int64           `json:"expires_in"`
	Obtained json.RawMessage `json:"obtained_at"`
	Expires  json.RawMessage `json:"expires_at"`
}

func timestamp(raw json.RawMessage) time.Time {
	s := strings.Trim(string(raw), "\"")
	if n, e := strconv.ParseInt(s, 10, 64); e == nil {
		if n > 1e12 {
			return time.UnixMilli(n)
		}
		return time.Unix(n, 0)
	}
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

func persist(path string, t tokens) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".oauth-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	err = json.NewEncoder(f).Encode(t)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

// Never propagate request bodies, response bodies or credential-bearing URLs.
func request(req *http.Request, out any) (int, error) {
	res, err := transport.Do(req)
	if err != nil {
		return 0, errors.New("social API unavailable")
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode/100 != 2 {
		return res.StatusCode, fmt.Errorf("social API HTTP %d", res.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out) != nil {
		return res.StatusCode, errors.New("invalid social API response")
	}
	return res.StatusCode, nil
}

func (c *XClient) token(ctx context.Context, force bool) (string, error) {
	path := c.cfg.StrayXTokensPath
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var old tokens
	if json.Unmarshal(raw, &old) != nil {
		return "", errors.New("invalid X token file")
	}
	expiry := timestamp(old.Expires)
	if expiry.IsZero() {
		start := timestamp(old.Obtained)
		if start.IsZero() {
			info, err := os.Stat(path)
			if err != nil {
				return "", err
			}
			start = info.ModTime()
		}
		expiry = start.Add(time.Duration(old.Lifetime) * time.Second)
	}
	if !force && old.Access != "" && expiry.After(time.Now().Add(10*time.Minute)) {
		return old.Access, nil
	}
	if old.Refresh == "" || c.cfg.StrayXClientID == "" || c.cfg.StrayXClientSecret == "" {
		return "", errors.New("missing X refresh credentials")
	}
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {old.Refresh}}
	req, err := http.NewRequestWithContext(ctx, "POST", c.base+"/oauth2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(c.cfg.StrayXClientID, c.cfg.StrayXClientSecret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var next tokens
	now := time.Now().Unix()
	if _, err = request(req, &next); err != nil {
		return "", err
	}
	if next.Access == "" || next.Lifetime <= 0 {
		return "", errors.New("invalid X refresh response")
	}
	if next.Refresh == "" {
		next.Refresh = old.Refresh
	}
	next.Obtained, _ = json.Marshal(now)
	next.Expires, _ = json.Marshal(now + next.Lifetime)
	return next.Access, persist(path, next)
}

func (c *XClient) call(ctx context.Context, method, path, body string) (Account, error) {
	tokenLock.Lock()
	defer tokenLock.Unlock()
	var result struct{ Data Account }
	for attempt := 0; attempt < 2; attempt++ {
		access, err := c.token(ctx, attempt > 0)
		if err != nil {
			return Account{}, err
		}
		req, err := http.NewRequestWithContext(ctx, method, c.base+path, strings.NewReader(body))
		if err != nil {
			return Account{}, err
		}
		req.Header.Set("Authorization", "Bearer "+access)
		req.Header.Set("Content-Type", "application/json")
		code, err := request(req, &result)
		if code == 401 && attempt == 0 {
			continue
		}
		if err != nil {
			return Account{}, err
		}
		if result.Data.ID == "" {
			return Account{}, errors.New("missing X id")
		}
		return result.Data, nil
	}
	return Account{}, errors.New("failed to authorize X")
}

func (c *XClient) VerifyMe(ctx context.Context) (Account, error) {
	a, err := c.call(ctx, "GET", "/users/me", "")
	if err == nil && a.ID != c.cfg.StrayXUserID {
		return Account{}, errors.New("unexpected X account")
	}
	return a, err
}

func (c *XClient) CreateTweet(ctx context.Context, text string) (string, error) {
	body, _ := json.Marshal(map[string]string{"text": text})
	a, err := c.call(ctx, "POST", "/tweets", string(body))
	return a.ID, err
}
