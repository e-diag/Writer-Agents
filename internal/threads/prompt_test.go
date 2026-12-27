package threads

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestShortenSystemPrompt(t *testing.T) {
	p := shortenSystem
	assert.Contains(t, p, "SKIP")
	assert.Contains(t, p, "80-140")
	assert.Contains(t, p, "1 или 2")
	assert.Contains(t, p, "Путин заявил о безработице")
	assert.Contains(t, p, "Только факты из текста")
	assert.Contains(t, p, "без ссылки на Telegram")
	assert.NotContains(t, p, "—")
	assert.NotContains(t, p, "–")
	assert.NotContains(t, p, "…")
	assert.Contains(t, strings.ToLower(p), "смерт")
	assert.Contains(t, strings.ToLower(p), "трагед")
}
