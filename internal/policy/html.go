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

// EscapeHTML escapes text for parse_mode=HTML.
func EscapeHTML(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}

// FixAmpersands escapes "&" that are not part of an entity.
var looseAmpRe = regexp.MustCompile(`&([^a-zA-Z#]|$)`)

func FixAmpersands(s string) string { return looseAmpRe.ReplaceAllString(s, "&amp;$1") }
