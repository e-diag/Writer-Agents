package threads

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/timofey/newsroom/internal/policy"
)

// tragedyStems are matched at a word start, case-insensitive, after ё→е.
// Non-fatal incidents (упал, госпитализирован) and oncology charity without
// a death word are left alone.
var tragedyStems = []string{
	"умер", "умерш",
	"скончал",
	"смерт", "смертельн",
	"погиб", "погибш", "гибел",
	"жертв",
	"самоубийств", "суицид",
	"убийств", "убил", "убила", "убили", "убит",
	"трагеди",
	"катастроф",
	"крушени",
	"разбился", "разбилась", "разбились",
	"похорон",
	"некролог",
	"казни", "казнен",
	"теракт",
	"давк",
	"утонул",
	"терминальн",
}

var tragedyPhrases = []string{
	"прощание с",
	"рак последней стадии",
	"рака последней стадии",
	"раком последней стадии",
	"раке последней стадии",
}

// IsTragedy reports whether text is about death, a fatality, murder, suicide,
// a funeral, or another tragedy that must not go to Threads.
func IsTragedy(text string) bool {
	folded := foldTragedy(text)
	if folded == "" {
		return false
	}
	for _, phrase := range tragedyPhrases {
		if hasPhrase(folded, phrase) {
			return true
		}
	}
	for _, stem := range tragedyStems {
		if hasUnnegatedStem(folded, stem) {
			return true
		}
	}
	return false
}

func foldTragedy(text string) string {
	s := strings.ToLower(policy.PlainText(text))
	return strings.ReplaceAll(s, "ё", "е")
}

func hasPhrase(text, phrase string) bool {
	start := 0
	for {
		i := strings.Index(text[start:], phrase)
		if i < 0 {
			return false
		}
		pos := start + i
		if wordStart(text, pos) && !negatedBefore(text, pos) {
			return true
		}
		start = pos + len(phrase)
		if start >= len(text) {
			return false
		}
	}
}

func hasUnnegatedStem(text, stem string) bool {
	start := 0
	for {
		i := strings.Index(text[start:], stem)
		if i < 0 {
			return false
		}
		pos := start + i
		if wordStart(text, pos) && !negatedBefore(text, pos) {
			return true
		}
		start = pos + 1
		if start >= len(text) {
			return false
		}
	}
}

func wordStart(text string, pos int) bool {
	if pos <= 0 {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(text[:pos])
	return !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

func negatedBefore(text string, pos int) bool {
	prefix := strings.TrimRight(text[:pos], " \t\n\r.,:;!?«»\"'()[]")
	if prefix == "" {
		return false
	}
	for _, neg := range []string{"без", "не", "нет", "никто не", "никого не"} {
		if prefix == neg || strings.HasSuffix(prefix, " "+neg) {
			return true
		}
	}
	return false
}

// skipReply reports the LLM sentinel that refuses a tragedy source.
func skipReply(content string) bool {
	s := strings.TrimSpace(content)
	if strings.EqualFold(s, "SKIP") {
		return true
	}
	s = strings.Trim(s, "`\"'")
	return strings.EqualFold(strings.TrimSpace(s), "SKIP")
}
