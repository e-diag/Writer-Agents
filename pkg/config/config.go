package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	ServiceName string
	LogLevel    string
	LogFormat   string

	PostgresDSN string
	RedisURL    string
	NATSURL     string
	NATSStream  string

	DedupCosineThreshold     float64
	DedupCosineHighThreshold float64
	TransientTextTTL         time.Duration
	IdempotencyTTL           time.Duration

	HTTPPort int

	OpenRouterAPIKey        string
	OpenRouterBaseURL       string
	OpenRouterEmbeddingModel string
	OpenRouterDefaultModel  string
	OpenRouterFastModel     string
	OpenRouterCreativeModel string
	AIRequestTimeout        time.Duration

	TelegramBotToken string
	AdminTelegramIDs []int64
	APIGatewayURL    string

	TelethonAPIID       int
	TelethonAPIHash     string
	TelethonSessionPath string

	HermesGatewayURL           string
	AIFallbackDirectOpenRouter bool
	OTELExporterEndpoint       string
}

func Load() (*Config, error) {
	cfg := &Config{
		ServiceName: getenv("SERVICE_NAME", "newsroom"),
		LogLevel:    getenv("LOG_LEVEL", "info"),
		LogFormat:   getenv("LOG_FORMAT", "json"),

		PostgresDSN: getenv("POSTGRES_DSN", "postgres://newsroom:changeme@localhost:5432/newsroom?sslmode=disable"),
		RedisURL:    getenv("REDIS_URL", "redis://localhost:6379/0"),
		NATSURL:     getenv("NATS_URL", "nats://localhost:4222"),
		NATSStream:  getenv("NATS_STREAM", "NEWSROOM"),

		DedupCosineThreshold:     getenvFloat("DEDUP_COSINE_THRESHOLD", 0.82),
		DedupCosineHighThreshold: getenvFloat("DEDUP_COSINE_HIGH_THRESHOLD", 0.92),
		TransientTextTTL:         getenvDuration("TRANSIENT_TEXT_TTL", 24*time.Hour),
		IdempotencyTTL:           getenvDuration("IDEMPOTENCY_TTL", 72*time.Hour),

		HTTPPort: getenvInt("HTTP_PORT", 8080),

		OpenRouterAPIKey:         os.Getenv("OPENROUTER_API_KEY"),
		OpenRouterBaseURL:        getenv("OPENROUTER_BASE_URL", "https://openrouter.ai/api/v1"),
		OpenRouterEmbeddingModel: getenv("OPENROUTER_EMBEDDING_MODEL", "openai/text-embedding-3-small"),
		OpenRouterDefaultModel:   getenv("OPENROUTER_DEFAULT_MODEL", "google/gemini-2.5-flash"),
		OpenRouterFastModel:      getenv("OPENROUTER_FAST_MODEL", "google/gemini-2.5-flash"),
		OpenRouterCreativeModel:  getenv("OPENROUTER_CREATIVE_MODEL", "anthropic/claude-sonnet-4"),
		AIRequestTimeout:         getenvDuration("AI_REQUEST_TIMEOUT", 120*time.Second),

		TelegramBotToken: os.Getenv("TELEGRAM_BOT_TOKEN"),
		AdminTelegramIDs: parseInt64List(os.Getenv("ADMIN_TELEGRAM_USER_IDS")),
		APIGatewayURL:    getenv("API_GATEWAY_URL", "http://api-gateway:8080"),

		TelethonAPIID:       getenvInt("TELETHON_API_ID", 0),
		TelethonAPIHash:     os.Getenv("TELETHON_API_HASH"),
		TelethonSessionPath: getenv("TELETHON_SESSION_PATH", "/data/telethon.session"),

		HermesGatewayURL:           getenv("HERMES_GATEWAY_URL", "http://hermes:8000"),
		AIFallbackDirectOpenRouter: getenvBool("AI_FALLBACK_DIRECT_OPENROUTER", true),
		OTELExporterEndpoint:       os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"),
	}

	if cfg.PostgresDSN == "" {
		return nil, fmt.Errorf("POSTGRES_DSN is required")
	}
	return cfg, nil
}

func parseInt64List(s string) []int64 {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	var ids []int64
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if n, err := strconv.ParseInt(p, 10, 64); err == nil {
			ids = append(ids, n)
		}
	}
	return ids
}

func getenvBool(key string, fallback bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return b
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getenvInt(key string, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

func getenvFloat(key string, fallback float64) float64 {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return fallback
	}
	return f
}

func getenvDuration(key string, fallback time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fallback
	}
	return d
}
