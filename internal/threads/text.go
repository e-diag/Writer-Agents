package threads

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/timofey/newsroom/internal/policy"
)

// MaxChars is the Threads text limit.
const MaxChars = 500

// ContentLines is how many lines the short post itself may take.
// A channel or post link, when it fits, goes on its own line after these.
const ContentLines = 3

// Sentence-initial filler the model is told not to use. The validator drops
// it when the model does it anyway. Only the start of a line is touched.
var aiLead = regexp.MustCompile(`(?i)^(важно отметить|стоит отметить|в заключение|давайте разберёмся|в современном мире)[:,]?\s+(что\s+)?`)

// Prepare turns model output into plain Threads text: no HTML, no em dash,
// en dash or ellipsis, at most ContentLines, at most MaxChars runes.
// link is appended on its own line when the body still reads as a post
// after making room for it.
func Prepare(raw, link string) string {
	body := policy.PlainText(raw)
	body = stripAILeads(body)
	body = policy.Sanitize(body)
	body = capLines(body, ContentLines)
	return fit(body, strings.TrimSpace(link), MaxChars)
}

// Fallback keeps the first ContentLines of an already published post when
// the model is not configured. Prepare still enforces the text rules.
func Fallback(raw string) string {
	return capLines(policy.PlainText(raw), ContentLines)
}

func stripAILeads(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		t := strings.TrimSpace(line)
		loc := aiLead.FindStringIndex(t)
		if loc == nil {
			continue
		}
		rest := strings.TrimSpace(t[loc[1]:])
		lines[i] = capitalize(rest)
	}
	return strings.Join(lines, "\n")
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	r, size := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError && size == 1 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[size:]
}

func capLines(s string, n int) string {
	if n < 1 {
		return ""
	}
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		lines = append(lines, line)
		if len(lines) == n {
			break
		}
	}
	return strings.Join(lines, "\n")
}

// fit appends link when the trimmed body stays at least 40 runes.
// The result is never longer than limit runes.
func fit(body, link string, limit int) string {
	body = cutRunes(body, limit)
	if link == "" || strings.Contains(body, link) {
		return body
	}
	extra := len([]rune("\n" + link))
	if extra >= limit {
		return body
	}
	room := limit - extra
	shortened := cutRunes(body, room)
	if len([]rune(shortened)) < 40 {
		return body
	}
	return shortened + "\n" + link
}

// cutRunes trims s to limit runes, preferring a sentence or word boundary
// in the second half so the cut does not land mid-word.
func cutRunes(s string, limit int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if limit <= 0 {
		return ""
	}
	if len(r) <= limit {
		return s
	}
	chunk := r[:limit]
	breakAt := -1
	for i := len(chunk) - 1; i >= len(chunk)/2; i-- {
		switch chunk[i] {
		case '\n', '.', '!', '?':
			breakAt = i + 1
		case ' ':
			if breakAt < 0 {
				breakAt = i
			}
		}
		if breakAt > 0 && (chunk[i] == '\n' || chunk[i] == '.' || chunk[i] == '!' || chunk[i] == '?') {
			break
		}
	}
	if breakAt <= 0 {
		for i := len(chunk) - 1; i > 0; i-- {
			if chunk[i] == ' ' {
				breakAt = i
				break
			}
		}
	}
	if breakAt > 0 {
		chunk = chunk[:breakAt]
	}
	return strings.TrimSpace(string(chunk))
}
