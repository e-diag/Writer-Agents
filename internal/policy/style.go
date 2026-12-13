package policy

import (
	"fmt"
	"regexp"
	"strings"
)

// Style rules of the owner for every published text:
//   - no em dash, no en dash, no ellipsis;
//   - avoid the "не X, а Y" construction and its mirror "X, а не Y";
//   - no links or @mentions that promote source channels.

var (
	emojiDashRe  = regexp.MustCompile(`(?m)^(\S{1,8})\s+[—–]\s+`)
	spacedDashRe = regexp.MustCompile(`\s+[—–]\s+`)
	rangeDashRe  = regexp.MustCompile(`(\d)\s*[–—]\s*(\d)`)
	bareDashRe   = regexp.MustCompile(`[—–]`)
	ellipsisRe   = regexp.MustCompile(`…|\.{3,}`)
	neARe        = regexp.MustCompile(`(?i)(^|[\s(«"])не\s+[^,.!?\n]{1,60},\s*а\s+`)
	// "X, а не Y" is the same contrast turned around ("Это прогноз, а не план").
	aNeRe        = regexp.MustCompile(`(?i),\s*а\s+не\s+[^\s,.!?]`)
	tmeLinkRe    = regexp.MustCompile(`(?i)<a\s+href="https?://t\.me/[^"]*">(.*?)</a>`)
	bareTmeRe    = regexp.MustCompile(`(?i)https?://t\.me/\S+`)
	mentionRe    = regexp.MustCompile(`(^|\s)@[A-Za-z][A-Za-z0-9_]{3,}`)
	multiSpaceRe = regexp.MustCompile(`[ \t]{2,}`)
	// "подробнее у @x", "источник: @x", "via @x" lose the whole fragment.
	creditRe      = regexp.MustCompile(`(?i)[,;]?\s*(подробнее|подробности|детали|источник|читайте|смотрите|via|по данным)\s*(у|в|на)?\s*:?\s*@[A-Za-z][A-Za-z0-9_]{3,}`)
	multiBreakRe  = regexp.MustCompile(`\n{3,}`)
	spaceBeforeRe = regexp.MustCompile(`\s+([,.:;!?])`)
)

// Sanitize rewrites forbidden punctuation deterministically. It is the last
// resort after the model was already asked to follow the rules.
func Sanitize(text string) string {
	t := strings.ReplaceAll(text, "\r\n", "\n")
	t = rangeDashRe.ReplaceAllString(t, "$1-$2")
	// "❤️ — да" reaction lines become "❤️ да".
	t = emojiDashRe.ReplaceAllString(t, "$1 ")
	t = replaceSpacedDashes(t)
	t = bareDashRe.ReplaceAllString(t, "-")
	t = ellipsisRe.ReplaceAllString(t, ".")
	t = strings.ReplaceAll(t, "..", ".")
	t = multiSpaceRe.ReplaceAllString(t, " ")
	t = spaceBeforeRe.ReplaceAllString(t, "$1")
	t = multiBreakRe.ReplaceAllString(t, "\n\n")
	return strings.TrimSpace(t)
}

// replaceSpacedDashes turns "A — B" into "A: B" when the sentence has no
// colon yet, otherwise into "A, B".
func replaceSpacedDashes(t string) string {
	var out strings.Builder
	lines := strings.Split(t, "\n")
	for i, line := range lines {
		for {
			loc := spacedDashRe.FindStringIndex(line)
			if loc == nil {
				break
			}
			before := line[:loc[0]]
			sentenceStart := strings.LastIndexAny(before, ".!?")
			repl := ": "
			if strings.Contains(before[sentenceStart+1:], ":") {
				repl = ", "
			}
			line = before + repl + line[loc[1]:]
		}
		out.WriteString(line)
		if i < len(lines)-1 {
			out.WriteByte('\n')
		}
	}
	return out.String()
}

// StripSourcePromotion removes t.me links and @mentions so we never advertise
// the channels we take news from. Link text is kept.
func StripSourcePromotion(text string, allowedMentions []string) string {
	t := tmeLinkRe.ReplaceAllString(text, "$1")
	t = bareTmeRe.ReplaceAllString(t, "")
	t = creditRe.ReplaceAllStringFunc(t, func(m string) string {
		for _, a := range allowedMentions {
			if strings.HasSuffix(strings.ToLower(m), "@"+strings.ToLower(strings.TrimPrefix(a, "@"))) {
				return m
			}
		}
		return ""
	})
	t = mentionRe.ReplaceAllStringFunc(t, func(m string) string {
		name := strings.TrimSpace(m)
		for _, a := range allowedMentions {
			if strings.EqualFold(name, "@"+strings.TrimPrefix(a, "@")) {
				return m
			}
		}
		if strings.HasPrefix(m, " ") || strings.HasPrefix(m, "\n") {
			return m[:1]
		}
		return ""
	})
	return t
}

// Violation is a style rule broken by a generated text.
type Violation struct {
	Rule   string
	Detail string
}

func (v Violation) String() string { return v.Rule + ": " + v.Detail }

// CheckStyle lists rule violations of a generated post. plainLimit is the
// maximum visible length (after removing HTML tags).
func CheckStyle(html string, plainLimit int) []Violation {
	var out []Violation
	plain := PlainText(html)
	if strings.ContainsAny(plain, "—–") {
		out = append(out, Violation{"dash", "текст содержит длинное или среднее тире"})
	}
	if strings.Contains(plain, "…") || strings.Contains(plain, "...") {
		out = append(out, Violation{"ellipsis", "текст содержит многоточие"})
	}
	if n := len(neARe.FindAllString(plain, -1)) + len(aNeRe.FindAllString(plain, -1)); n > 0 {
		out = append(out, Violation{"ne_a", fmt.Sprintf("конструкция «не X, а Y» встречается %d раз", n)})
	}
	if l := len([]rune(plain)); plainLimit > 0 && l > plainLimit {
		out = append(out, Violation{"length", fmt.Sprintf("длина %d символов, лимит %d", l, plainLimit)})
	}
	if err := ValidateHTML(html); err != nil {
		out = append(out, Violation{"html", err.Error()})
	}
	if strings.TrimSpace(plain) == "" {
		out = append(out, Violation{"empty", "пустой текст"})
	}
	return out
}

// HasBlocking reports whether violations cannot be fixed by Sanitize.
func HasBlocking(vs []Violation) bool {
	for _, v := range vs {
		switch v.Rule {
		case "length", "html", "empty", "ne_a":
			return true
		}
	}
	return false
}

// TrimToLimit cuts plain text at a sentence boundary so that the visible
// length fits the limit. HTML tags are dropped when trimming is needed.
func TrimToLimit(html string, limit int) string {
	if len([]rune(PlainText(html))) <= limit {
		return html
	}
	plain := []rune(PlainText(html))
	cut := string(plain[:limit])
	if i := strings.LastIndexAny(cut, ".!?"); i > len(cut)/2 {
		cut = cut[:i+1]
	} else if i := strings.LastIndex(cut, " "); i > 0 {
		cut = cut[:i] + "."
	}
	return EscapeHTML(strings.TrimSpace(cut))
}
