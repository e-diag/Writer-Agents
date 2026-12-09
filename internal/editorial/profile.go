// Package editorial holds channel profiles, prompts and the routing rules
// that decide which channel gets which story.
package editorial

import (
	_ "embed"
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

//go:embed channels.yaml
var defaultChannels []byte

// Window is the daily publishing window in local time.
type Window struct {
	Start string `yaml:"start"`
	End   string `yaml:"end"`
}

// Profile is the editorial configuration of one target channel.
type Profile struct {
	ID                  string   `yaml:"id"`
	Chat                string   `yaml:"chat"`
	Title               string   `yaml:"title"`
	Signature           string   `yaml:"signature"`
	Topics              string   `yaml:"topics"`
	Style               string   `yaml:"style"`
	Examples            []string `yaml:"examples"`
	Window              Window   `yaml:"window"`
	Timezone            string   `yaml:"timezone"`
	MaxPostsPerDay      int      `yaml:"max_posts_per_day"`
	MinIntervalMinutes  int      `yaml:"min_interval_minutes"`
	MinImportance       float64  `yaml:"min_importance"`
	MinFit              float64  `yaml:"min_fit"`
	UrgentMinImportance float64  `yaml:"urgent_min_importance"`
	MaxChars            int      `yaml:"max_chars"`
	TTLHours            int      `yaml:"ttl_hours"`
	Disabled            bool     `yaml:"disabled"`
}

// MinInterval as a duration.
func (p Profile) MinInterval() time.Duration {
	return time.Duration(p.MinIntervalMinutes) * time.Minute
}

// TTL is how long a written post may wait in the queue before it is stale.
func (p Profile) TTL() time.Duration { return time.Duration(p.TTLHours) * time.Hour }

// Username returns the public username without "@", or "" for numeric chats.
func (p Profile) Username() string {
	if strings.HasPrefix(p.Chat, "@") {
		return strings.TrimPrefix(p.Chat, "@")
	}
	return ""
}

// PostLink builds a public t.me link to a message.
func (p Profile) PostLink(messageID int64) string {
	if u := p.Username(); u != "" {
		return fmt.Sprintf("https://t.me/%s/%d", u, messageID)
	}
	id := strings.TrimPrefix(p.Chat, "-100")
	return fmt.Sprintf("https://t.me/c/%s/%d", id, messageID)
}

type file struct {
	Channels []Profile `yaml:"channels"`
}

// LoadProfiles reads profiles from path, or the embedded defaults if empty.
func LoadProfiles(path, defaultTZ string) ([]Profile, error) {
	raw := defaultChannels
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read channels file: %w", err)
		}
		raw = b
	}
	return ParseProfiles(raw, defaultTZ)
}

// ParseProfiles parses and validates YAML profiles.
func ParseProfiles(raw []byte, defaultTZ string) ([]Profile, error) {
	var f file
	if err := yaml.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("parse channels: %w", err)
	}
	seen := map[string]bool{}
	var out []Profile
	for _, p := range f.Channels {
		if p.ID == "" || p.Chat == "" {
			return nil, fmt.Errorf("channel profile needs id and chat")
		}
		if seen[p.ID] {
			return nil, fmt.Errorf("duplicate channel id %q", p.ID)
		}
		seen[p.ID] = true
		if p.Timezone == "" {
			p.Timezone = defaultTZ
		}
		if _, err := time.LoadLocation(p.Timezone); err != nil {
			return nil, fmt.Errorf("channel %s timezone: %w", p.ID, err)
		}
		if p.Window.Start == "" {
			p.Window = Window{Start: "10:00", End: "20:00"}
		}
		if _, _, err := parseClock(p.Window.Start); err != nil {
			return nil, fmt.Errorf("channel %s window start: %w", p.ID, err)
		}
		if _, _, err := parseClock(p.Window.End); err != nil {
			return nil, fmt.Errorf("channel %s window end: %w", p.ID, err)
		}
		if p.MaxPostsPerDay <= 0 {
			p.MaxPostsPerDay = 12
		}
		if p.MaxChars <= 0 {
			p.MaxChars = 900
		}
		if p.TTLHours <= 0 {
			p.TTLHours = 8
		}
		if p.MinFit <= 0 {
			p.MinFit = 0.6
		}
		if p.UrgentMinImportance <= 0 {
			p.UrgentMinImportance = 0.9
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no channels configured")
	}
	return out, nil
}

func parseClock(s string) (int, int, error) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, 0, err
	}
	return t.Hour(), t.Minute(), nil
}
