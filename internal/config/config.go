// Package config loads runtime configuration from environment variables.
// Secrets are only ever read from the environment, never from files in git.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config is the full runtime configuration of the newsroom service.
type Config struct {
	DatabaseURL string
	HTTPAddr    string
	LogLevel    string
	MediaDir    string
	// ChannelsFile overrides the embedded channel profiles when set.
	ChannelsFile string
	Timezone     string

	// Tokens for the HTTP API. Empty token disables the corresponding API.
	APIToken    string
	IngestToken string

	// Telegram Bot API.
	BotToken       string
	BotAPIBase     string
	AdminUserIDs   []int64
	AlertChatID    int64
	DryRun         bool
	PublishEnabled bool

	// LLM routing. Each list is "provider:model" in priority order.
	OpenAIKey          string
	XAIKey             string
	OpenRouterKey      string
	OpenAIBaseURL      string
	XAIBaseURL         string
	OpenRouterBaseURL  string
	ClassifierModels   []string
	WriterModels       []string
	VisionModels       []string
	InsightModels      []string
	EmbeddingModel     string
	EmbeddingDims      int
	ImageModel         string
	ImageEnabled       bool
	ReasoningEffort    string
	LLMTimeout         time.Duration
	DailyBudgetUSD     float64
	ModelPricesJSON    string
	WatermarkCheck     bool
	UncheckedPhotoKeep bool

	// Pipeline tuning.
	CollectWindow    time.Duration
	DedupWindow      time.Duration
	DedupHigh        float64
	DedupLow         float64
	LexicalDedupHigh float64
	// Meaning-based repeat check of drafts against published and queued posts.
	RepeatCheck         bool
	RepeatWindow        time.Duration
	RepeatHigh          float64
	RepeatLow           float64
	MaxChannelsPerStory int
	Workers             int

	// Watchdogs.
	CollectorStaleAfter   time.Duration
	SilenceAlertAfter     time.Duration
	NoPostsAlertAfter     time.Duration
	PublisherStartupGrace time.Duration

	// X (Twitter) source, disabled by default.
	XEnabled      bool
	XBearerToken  string
	XUsernames    []string
	XListID       string
	XPollInterval time.Duration
	XAPIBase      string

	// Threads mirror of eDNews. Enabled only when the flag is on and both
	// credentials are set. A missing token keeps the mirror off.
	ThreadsEnabled     bool
	ThreadsAccessToken string
	ThreadsUserID      string
	ThreadsAPIBase     string
	// ThreadsAppendLink adds the Telegram post or channel URL at the end of a
	// Threads post. Off by default.
	ThreadsAppendLink       bool
	StrayEnabled            bool
	StrayXClientID          string
	StrayXClientSecret      string
	StrayXUserID            string
	StrayXTokensPath        string
	StrayThreadsAccessToken string
	StrayThreadsUserID      string
	StrayKnowledgePath      string
	StrayJokersDir          string
	StrayModel              string
	StrayPlanHour           int
}

const StrayAstra = "openrouter:openai/gpt-6.3-astra"

// Load reads configuration from the environment.
func Load() (*Config, error) {
	c := &Config{
		StrayEnabled:            envBool("STRAY_ENABLED", false),
		StrayXClientID:          env("STRAY_X_CLIENT_ID", ""),
		StrayXClientSecret:      env("STRAY_X_CLIENT_SECRET", ""),
		StrayXUserID:            env("STRAY_X_USER_ID", "2134918301386162176"),
		StrayXTokensPath:        env("STRAY_X_TOKENS_PATH", "/data/media/stray-clash/x_oauth_tokens.json"),
		StrayThreadsAccessToken: env("STRAY_THREADS_ACCESS_TOKEN", ""),
		StrayThreadsUserID:      env("STRAY_THREADS_USER_ID", "30250444427894571"),
		StrayKnowledgePath:      env("STRAY_KNOWLEDGE_PATH", "/data/media/stray-clash/knowledge/GUIDE_KNOWLEDGE.md"),
		StrayJokersDir:          env("STRAY_JOKERS_DIR", "/data/media/stray-clash/jokers"),
		StrayModel:              env("STRAY_MODEL", StrayAstra),
		StrayPlanHour:           envInt("STRAY_PLAN_HOUR", 20),

		DatabaseURL:  env("DATABASE_URL", env("POSTGRES_DSN", "")),
		HTTPAddr:     env("HTTP_ADDR", ":8080"),
		LogLevel:     env("LOG_LEVEL", "info"),
		MediaDir:     env("MEDIA_DIR", "/data/media"),
		ChannelsFile: env("CHANNELS_FILE", ""),
		Timezone:     env("NEWSROOM_TZ", "Europe/Moscow"),

		APIToken:    env("API_TOKEN", ""),
		IngestToken: env("INGEST_TOKEN", ""),

		BotToken:       env("TELEGRAM_BOT_TOKEN", ""),
		BotAPIBase:     env("TELEGRAM_API_BASE", "https://api.telegram.org"),
		DryRun:         envBool("DRY_RUN", false),
		PublishEnabled: envBool("PUBLISH_ENABLED", true),

		OpenAIKey:          env("OPENAI_API_KEY", ""),
		XAIKey:             env("XAI_API_KEY", ""),
		OpenRouterKey:      env("OPENROUTER_API_KEY", ""),
		OpenAIBaseURL:      env("OPENAI_BASE_URL", "https://api.openai.com/v1"),
		XAIBaseURL:         env("XAI_BASE_URL", "https://api.x.ai/v1"),
		OpenRouterBaseURL:  env("OPENROUTER_BASE_URL", "https://openrouter.ai/api/v1"),
		ClassifierModels:   envList("LLM_CLASSIFIER_MODELS", "openrouter:openai/gpt-6-luna,openrouter:x-ai/grok-4.3"),
		WriterModels:       envList("LLM_WRITER_MODELS", "openrouter:openai/gpt-6.1-terra,openrouter:x-ai/grok-4.3"),
		VisionModels:       envList("LLM_VISION_MODELS", "openrouter:openai/gpt-6-luna,openrouter:x-ai/grok-4.3"),
		InsightModels:      envList("LLM_INSIGHT_MODELS", "openrouter:openai/gpt-6.1-terra,openrouter:x-ai/grok-4.3"),
		EmbeddingModel:     env("EMBEDDING_MODEL", "openrouter:openai/text-embedding-3-small"),
		EmbeddingDims:      envInt("EMBEDDING_DIMENSIONS", 1536),
		ImageModel:         env("IMAGE_MODEL", "xai:grok-imagine-image"),
		ImageEnabled:       envBool("IMAGE_GENERATION_ENABLED", false),
		ReasoningEffort:    env("LLM_REASONING_EFFORT", "low"),
		LLMTimeout:         envDuration("LLM_TIMEOUT", 90*time.Second),
		DailyBudgetUSD:     envFloat("LLM_DAILY_BUDGET_USD", 3),
		ModelPricesJSON:    env("LLM_MODEL_PRICES", ""),
		WatermarkCheck:     envBool("WATERMARK_CHECK_ENABLED", true),
		UncheckedPhotoKeep: envBool("KEEP_UNCHECKED_PHOTOS", false),

		CollectWindow:       envDuration("COLLECT_WINDOW", 3*time.Minute),
		DedupWindow:         envDuration("DEDUP_WINDOW", 48*time.Hour),
		DedupHigh:           envFloat("DEDUP_COSINE_HIGH", 0.90),
		DedupLow:            envFloat("DEDUP_COSINE_LOW", 0.80),
		LexicalDedupHigh:    envFloat("DEDUP_LEXICAL_HIGH", 0.55),
		RepeatCheck:         envBool("REPEAT_CHECK_ENABLED", true),
		RepeatWindow:        envDuration("REPEAT_WINDOW", 48*time.Hour),
		RepeatHigh:          envFloat("REPEAT_COSINE_HIGH", 0.90),
		RepeatLow:           envFloat("REPEAT_COSINE_LOW", 0.55),
		MaxChannelsPerStory: envInt("ROUTE_MAX_CHANNELS", 1),
		Workers:             envInt("WORKERS", 4),

		CollectorStaleAfter:   envDuration("COLLECTOR_STALE_AFTER", 10*time.Minute),
		SilenceAlertAfter:     envDuration("SILENCE_ALERT_AFTER", 24*time.Hour),
		NoPostsAlertAfter:     envDuration("NO_POSTS_ALERT_AFTER", 90*time.Minute),
		PublisherStartupGrace: envDuration("PUBLISHER_STARTUP_GRACE", 10*time.Minute),

		XEnabled:      envBool("X_ENABLED", false),
		XBearerToken:  env("X_BEARER_TOKEN", ""),
		XUsernames:    envList("X_USERNAMES", ""),
		XListID:       env("X_LIST_ID", ""),
		XPollInterval: envDuration("X_POLL_INTERVAL", 10*time.Minute),
		XAPIBase:      env("X_API_BASE", "https://api.x.com/2"),

		ThreadsAccessToken: env("THREADS_ACCESS_TOKEN", ""),
		ThreadsUserID:      env("THREADS_USER_ID", ""),
		ThreadsAPIBase:     env("THREADS_API_BASE", "https://graph.threads.net"),
		ThreadsAppendLink:  envBool("THREADS_APPEND_LINK", false),
	}
	c.ThreadsEnabled = envBool("THREADS_ENABLED", false) && c.ThreadsAccessToken != "" && c.ThreadsUserID != ""
	var err error
	if c.AdminUserIDs, err = envInt64List("ADMIN_TELEGRAM_USER_IDS"); err != nil {
		return nil, err
	}
	if v := env("ALERT_TELEGRAM_CHAT_ID", ""); v != "" {
		if c.AlertChatID, err = strconv.ParseInt(v, 10, 64); err != nil {
			return nil, fmt.Errorf("ALERT_TELEGRAM_CHAT_ID: %w", err)
		}
	}
	return c, c.Validate()
}

// Validate checks invariants that would otherwise fail late.
func (c *Config) Validate() error {
	if c.StrayEnabled && (c.StrayModel != StrayAstra || c.StrayPlanHour < 0 || c.StrayPlanHour > 23) {
		return fmt.Errorf("enabling Stray Clash requires Astra 6.3 and a plan hour from 0 to 23")
	}
	if c.DatabaseURL == "" {
		return fmt.Errorf("DATABASE_URL is required")
	}
	if c.RepeatLow > c.RepeatHigh {
		return fmt.Errorf("REPEAT_COSINE_LOW must be <= REPEAT_COSINE_HIGH")
	}
	if c.DedupLow > c.DedupHigh {
		return fmt.Errorf("DEDUP_COSINE_LOW must be <= DEDUP_COSINE_HIGH")
	}
	if c.MaxChannelsPerStory < 1 {
		return fmt.Errorf("ROUTE_MAX_CHANNELS must be >= 1")
	}
	// One event is published in exactly one channel. An old env value of 2
	// must not bring the two-channel wording back.
	if c.MaxChannelsPerStory > 1 {
		c.MaxChannelsPerStory = 1
	}
	if c.Workers < 1 {
		c.Workers = 1
	}
	if _, err := time.LoadLocation(c.Timezone); err != nil {
		return fmt.Errorf("NEWSROOM_TZ: %w", err)
	}
	if c.XEnabled && c.XBearerToken == "" {
		return fmt.Errorf("X_ENABLED=true requires X_BEARER_TOKEN")
	}
	return nil
}

// IsAdmin reports whether a Telegram user id may approve actions.
func (c *Config) IsAdmin(userID int64) bool {
	for _, id := range c.AdminUserIDs {
		if id == userID {
			return true
		}
	}
	return false
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func envBool(key string, def bool) bool {
	v := strings.ToLower(env(key, ""))
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	return def
}

func envInt(key string, def int) int {
	if v, err := strconv.Atoi(env(key, "")); err == nil {
		return v
	}
	return def
}

func envFloat(key string, def float64) float64 {
	if v, err := strconv.ParseFloat(env(key, ""), 64); err == nil {
		return v
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	if v, err := time.ParseDuration(env(key, "")); err == nil {
		return v
	}
	return def
}

func envList(key, def string) []string {
	raw := env(key, def)
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func envInt64List(key string) ([]int64, error) {
	var out []int64
	for _, p := range envList(key, "") {
		id, err := strconv.ParseInt(p, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%s: %q is not a number", key, p)
		}
		out = append(out, id)
	}
	return out, nil
}
