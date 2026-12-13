package editorial

import (
	"regexp"
	"strings"
)

// SignatureLink returns the channel signature as a clickable HTML link to the
// channel, e.g. <a href="https://t.me/ediagNews">eDNews</a>. Empty when the
// profile has no signature.
func (p Profile) SignatureLink() string {
	if p.Signature == "" {
		return ""
	}
	u := p.Username()
	if u == "" {
		return p.Signature
	}
	return "<a href=\"https://t.me/" + u + "\">" + p.Signature + "</a>"
}

var trailingAnchorRe = regexp.MustCompile("(?s)<a\\s+href=\"[^\"]*\">([^<]*)</a>\\s*$")

// WithSignatureLink makes sure the post ends with the channel signature as a
// clickable link. It is idempotent: a plain, already linked or missing
// signature all end up as exactly one linked signature on the last line.
func WithSignatureLink(text string, p Profile) string {
	if p.Signature == "" {
		return text
	}
	link := p.SignatureLink()
	t := strings.TrimSpace(text)
	if strings.HasSuffix(t, link) {
		return t
	}
	if m := trailingAnchorRe.FindStringSubmatch(t); m != nil && strings.TrimSpace(m[1]) == p.Signature {
		return strings.TrimSpace(t[:len(t)-len(m[0])]) + "\n\n" + link
	}
	if strings.HasSuffix(t, p.Signature) {
		before := t[:len(t)-len(p.Signature)]
		if before == "" || strings.HasSuffix(before, "\n") {
			body := strings.TrimSpace(before)
			if body == "" {
				return link
			}
			return body + "\n\n" + link
		}
	}
	return t + "\n\n" + link
}
