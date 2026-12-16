package threads

import (
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/timofey/newsroom/internal/pipeline"
)

// ChannelLink is the public eDNews link appended when a per-post link is
// missing or the post link does not fit.
const ChannelLink = "https://t.me/ediagNews"

// PostLink returns the public Telegram link of a published eDNews message,
// or ChannelLink when the message id was not stored.
func PostLink(messageIDs []int64) string {
	if len(messageIDs) == 0 || messageIDs[0] == 0 {
		return ChannelLink
	}
	return fmt.Sprintf("%s/%d", ChannelLink, messageIDs[0])
}

// PublicPhotoURL returns the first photo whose URL Threads can fetch.
// Local files, private hosts and Telegram file URLs are not public, and a
// post without a public photo is published as TEXT.
func PublicPhotoURL(items []pipeline.MediaItem) string {
	for _, m := range items {
		if m.Kind != "photo" {
			continue
		}
		if u, ok := PublicURL(m.URL); ok {
			return u
		}
	}
	return ""
}

// PublicURL reports whether raw is an http(s) URL on a public host.
func PublicURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", false
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return "", false
	}
	if u.User != nil {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "localhost", "t.me", "telegram.me":
		return "", false
	}
	if strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, "telegram.org") {
		return "", false
	}
	if ip := net.ParseIP(host); ip != nil {
		if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
			return "", false
		}
	}
	return u.String(), true
}
