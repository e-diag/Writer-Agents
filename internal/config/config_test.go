package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadDefaultsAndValidate(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("ADMIN_TELEGRAM_USER_IDS", "11, 22")
	t.Setenv("ALERT_TELEGRAM_CHAT_ID", "11")
	c, err := Load()
	require.NoError(t, err)
	assert.Equal(t, "Europe/Moscow", c.Timezone)
	assert.Equal(t, 1, c.MaxChannelsPerStory)
	t.Setenv("ROUTE_MAX_CHANNELS", "2")
	c, err = Load()
	require.NoError(t, err)
	assert.Equal(t, 1, c.MaxChannelsPerStory, "ROUTE_MAX_CHANNELS above 1 is clamped")
	t.Setenv("ROUTE_MAX_CHANNELS", "1")
	assert.Equal(t, []string{"openrouter:openai/gpt-6.1-terra", "openrouter:x-ai/grok-4.3"}, c.WriterModels)
	assert.False(t, c.ImageEnabled)
	assert.False(t, c.XEnabled)
	assert.True(t, c.IsAdmin(22))
	assert.False(t, c.IsAdmin(33))
	assert.Equal(t, int64(11), c.AlertChatID)
	assert.Equal(t, 3.0, c.DailyBudgetUSD)
	assert.Equal(t, 10*time.Minute, c.PublisherStartupGrace)
	assert.False(t, c.ThreadsEnabled)
	assert.False(t, c.ThreadsAppendLink)
	assert.Equal(t, "https://graph.threads.net", c.ThreadsAPIBase)

	t.Setenv("X_ENABLED", "true")
	_, err = Load()
	assert.Error(t, err, "X needs a bearer token")
	t.Setenv("X_ENABLED", "false")

	t.Setenv("ADMIN_TELEGRAM_USER_IDS", "abc")
	_, err = Load()
	assert.Error(t, err)
	t.Setenv("ADMIN_TELEGRAM_USER_IDS", "")

	t.Setenv("DATABASE_URL", "")
	_, err = Load()
	assert.Error(t, err)
}

func TestThreadsFlagNeedsCredentials(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("THREADS_ENABLED", "true")
	c, err := Load()
	require.NoError(t, err)
	assert.False(t, c.ThreadsEnabled, "missing token keeps the mirror off")

	t.Setenv("THREADS_ACCESS_TOKEN", "token")
	t.Setenv("THREADS_USER_ID", "1789")
	c, err = Load()
	require.NoError(t, err)
	assert.True(t, c.ThreadsEnabled)
	assert.False(t, c.ThreadsAppendLink)
	assert.Equal(t, "token", c.ThreadsAccessToken)
	assert.Equal(t, "1789", c.ThreadsUserID)

	t.Setenv("THREADS_APPEND_LINK", "true")
	c, err = Load()
	require.NoError(t, err)
	assert.True(t, c.ThreadsAppendLink)
}
