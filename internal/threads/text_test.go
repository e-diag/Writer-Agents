package threads

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

func TestPrepareDropsDashesEllipsisAndHTML(t *testing.T) {
	got := Prepare("<b>Цена</b> — 10… рублей, диапазон 5–7.", "")
	assert.NotContains(t, got, "—")
	assert.NotContains(t, got, "–")
	assert.NotContains(t, got, "…")
	assert.NotContains(t, got, "...")
	assert.NotContains(t, got, "<")
	assert.Contains(t, got, "Цена")
	assert.Contains(t, got, "10")
	assert.Contains(t, got, "5-7")
}

func TestPrepareStripsAILeadAndCapsLines(t *testing.T) {
	got := Prepare("Важно отметить, что ставка выросла.\n\nВторая строка.\nТретья.\nЧетвёртая лишняя.", "")
	assert.Equal(t, "Ставка выросла.\nВторая строка.\nТретья.", got)
	assert.NotContains(t, got, "Важно отметить")
}

func TestPrepareCutsTo500(t *testing.T) {
	got := Prepare(strings.Repeat("а", 600), "")
	assert.LessOrEqual(t, utf8.RuneCountInString(got), MaxChars)
	assert.Equal(t, MaxChars, utf8.RuneCountInString(got))

	words := strings.Repeat("слово ", 200)
	got = Prepare(words, "")
	assert.LessOrEqual(t, utf8.RuneCountInString(got), MaxChars)
	assert.NotContains(t, got, "—")
}

func TestPrepareAppendsLinkWhenItFits(t *testing.T) {
	got := Prepare("Банк поднял ставку до максимума за тридцать один год.", ChannelLink)
	assert.True(t, strings.HasSuffix(got, "\n"+ChannelLink), got)
	assert.LessOrEqual(t, utf8.RuneCountInString(got), MaxChars)
	assert.Equal(t, 1, strings.Count(got, ChannelLink))
}

func TestPrepareDropsLinkThatWouldEraseTheText(t *testing.T) {
	longLink := "https://t.me/" + strings.Repeat("a", 470)
	got := Prepare("Коротко и по делу, без воды.", longLink)
	assert.NotContains(t, got, longLink)
	assert.LessOrEqual(t, utf8.RuneCountInString(got), MaxChars)
}

func TestPrepareKeepsLinkByTrimmingALongBody(t *testing.T) {
	got := Prepare(strings.Repeat("новость ", 80), "https://t.me/ediagNews/42")
	assert.Contains(t, got, "https://t.me/ediagNews/42")
	assert.LessOrEqual(t, utf8.RuneCountInString(got), MaxChars)
	for _, bad := range []string{"—", "–", "…", "<b>"} {
		assert.NotContains(t, got, bad)
	}
}

func TestFallbackKeepsThreeLines(t *testing.T) {
	got := Fallback("<b>Раз</b>\n\nДва\nТри\nЧетыре")
	assert.Equal(t, "Раз\nДва\nТри", got)
}
