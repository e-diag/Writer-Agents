package policy

import (
	"fmt"
	"html"
	"regexp"
	"strings"
)

// Telegram Bot API HTML subset.
var allowedTags = map[string]bool{
	"b": true, "strong": true, "i": true, "em": true, "u": true, "ins": true,
	"s": true, "strike": true, "del": true, "a": true, "code": true, "pre": true,
	"blockquote": true, "tg-spoiler": true, "span": true,
}

var tagRe = regexp.MustCompile(`<(/?)([a-zA-Z-]+)([^>]*)>`)

// ValidateHTML checks that only Telegram tags are used and they are balanced.
func ValidateHTML(s string) error {
	var stack []string
	for _, m := range tagRe.FindAllStringSubmatch(s, -1) {
		closing, name := m[1] == "/", strings.ToLower(m[2])
		if !allowedTags[name] {
			return fmt.Errorf("тег <%s> не поддерживается Telegram", name)
		}
		if name == "a" && !closing && !strings.Contains(m[3], "href=") {
			return fmt.Errorf("ссылка без href")
		}
		if !closing {
			stack = append(stack, name)
			continue
		}
		if len(stack) == 0 || stack[len(stack)-1] != name {
			return fmt.Errorf("незакрытый или лишний тег </%s>", name)
		}
		stack = stack[:len(stack)-1]
	}
	if len(stack) > 0 {
		return fmt.Errorf("незакрытый тег <%s>", stack[len(stack)-1])
	}
	// A bare "<" or "&" that is not an entity breaks Telegram parsing.
	rest := tagRe.ReplaceAllString(s, "")
	if strings.Contains(rest, "<") || strings.Contains(rest, ">") {
		return fmt.Errorf("неэкранированный символ < или >")
	}
	return nil
}

// PlainText strips tags and unescapes entities (visible text).
func PlainText(s string) string {
	return html.UnescapeString(tagRe.ReplaceAllString(s, ""))
}

// EscapeHTML escapes text for parse_mode=HTML. It is for plain text only:
// calling it on a string that already contains Telegram tags turns those tags
// into visible text. BoldFirstLine adds real <b> tags and must run after any
// escape of the body.
func EscapeHTML(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}

var boldWrapRe = regexp.MustCompile(`(?i)^\s*<(b|strong)>(.*)</(b|strong)>\s*$`)

// BoldFirstLine wraps the first non-empty line in <b></b> when the model
// left the title plain. A line that is already one bold span is left as <b>.
// The tags are real HTML, not escaped entities.
func BoldFirstLine(s string) string {
	if strings.TrimSpace(s) == "" {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if m := boldWrapRe.FindStringSubmatch(trimmed); m != nil && strings.EqualFold(m[1], m[3]) && !strings.Contains(strings.ToLower(m[2]), "<b") && !strings.Contains(strings.ToLower(m[2]), "<strong") {
			lines[i] = "<b>" + strings.TrimSpace(m[2]) + "</b>"
			return strings.Join(lines, "\n")
		}
		inner := trimmed
		for _, tag := range []string{"b", "strong"} {
			inner = strings.ReplaceAll(inner, "<"+tag+">", "")
			inner = strings.ReplaceAll(inner, "</"+tag+">", "")
			inner = strings.ReplaceAll(inner, "<"+strings.ToUpper(tag)+">", "")
			inner = strings.ReplaceAll(inner, "</"+strings.ToUpper(tag)+">", "")
		}
		lines[i] = "<b>" + strings.TrimSpace(inner) + "</b>"
		return strings.Join(lines, "\n")
	}
	return s
}

// FixAmpersands escapes "&" that are not part of an entity.
var looseAmpRe = regexp.MustCompile(`&([^a-zA-Z#]|$)`)

func FixAmpersands(s string) string { return looseAmpRe.ReplaceAllString(s, "&amp;$1") }
