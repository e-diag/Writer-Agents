package telegramfmt

const MaxMessageLength = 4096

func ValidateAndTrim(content, parseMode string) string {
	if parseMode == "" {
		parseMode = "HTML"
	}
	runes := []rune(content)
	if len(runes) <= MaxMessageLength {
		return content
	}
	return string(runes[:MaxMessageLength-3]) + "..."
}

func EscapeHTML(s string) string {
	replacer := []struct{ old, new string }{
		{"&", "&amp;"},
		{"<", "&lt;"},
		{">", "&gt;"},
	}
	result := s
	for _, r := range replacer {
		result = replaceAll(result, r.old, r.new)
	}
	return result
}

func replaceAll(s, old, new string) string {
	for {
		i := indexOf(s, old)
		if i < 0 {
			return s
		}
		s = s[:i] + new + s[i+len(old):]
	}
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
