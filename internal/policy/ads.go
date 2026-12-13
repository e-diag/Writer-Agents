// Package policy contains deterministic content rules: ad and war
// pre-filters, text style rules and Telegram formatting checks. The LLM is the
// main classifier; these rules are cheap guards that run before and after it.
package policy

import (
	"regexp"
	"strings"
)

// AdSignal describes why a source post looks like an advertisement.
type AdSignal struct {
	Score   int
	Reasons []string
}

// IsAd reports whether the score is high enough to drop the post without
// asking the model.
func (a AdSignal) IsAd() bool { return a.Score >= 3 }

type adRule struct {
	re     *regexp.Regexp
	weight int
	name   string
}

var adRules = []adRule{
	// Russian ad labelling law: "erid" token and "Реклама" disclaimer are a
	// near certain sign of a paid post.
	{regexp.MustCompile(`(?i)\berid\s*[:=]?\s*[a-z0-9]{6,}`), 3, "erid"},
	{regexp.MustCompile(`(?i)(^|\n)\s*#?реклама([^\p{L}]|$)`), 3, "реклама label"},
	{regexp.MustCompile(`(?i)на правах рекламы`), 3, "на правах рекламы"},
	{regexp.MustCompile(`(?i)рекламодател|ИНН\s*\d{10}`), 2, "advertiser info"},
	{regexp.MustCompile(`(?i)промокод`), 2, "promo code"},
	{regexp.MustCompile(`(?i)скидк[аиу]\s+\d+\s*%`), 2, "discount"},
	{regexp.MustCompile(`(?i)партн[её]рск(ий|ая|ое)\s+(пост|материал)`), 3, "partner post"},
	{regexp.MustCompile(`(?i)\bInside!?\b.*реклам|зарабатывать на рекламе`), 3, "ad network"},
	{regexp.MustCompile(`(?i)подписывайтесь|подпишись на (наш )?канал|переходи(те)? по ссылке`), 1, "subscribe call"},
	{regexp.MustCompile(`(?i)(успей|успейте|только сегодня|предложение исчезает|осталось \d+ мест)`), 2, "urgency sales"},
	{regexp.MustCompile(`(?i)\b(ref|utm_source|promo)=`), 1, "tracking link"},
	{regexp.MustCompile(`(?i)(купить|заказать|оформить подписку).{0,40}(₽|руб)`), 1, "price offer"},
	{regexp.MustCompile(`(?i)(розыгрыш|конкурс|giveaway)`), 1, "giveaway"},
}

// DetectAd scores a source post. hasURLButtons is true when the post carries
// inline URL buttons, which channels mostly use for ads.
func DetectAd(text string, hasURLButtons bool) AdSignal {
	var s AdSignal
	for _, r := range adRules {
		if r.re.MatchString(text) {
			s.Score += r.weight
			s.Reasons = append(s.Reasons, r.name)
		}
	}
	if hasURLButtons {
		s.Score++
		s.Reasons = append(s.Reasons, "url buttons")
	}
	return s
}

// warRe matches unambiguous war vocabulary. The LLM classifier catches the
// subtle cases; this guard only saves model calls on obvious ones.
// Go's \b is ASCII only, so Cyrillic word boundaries are spelled out.
var warRe = regexp.MustCompile(`(?i)(^|[^\p{L}])(войн[аыеуой]|военн(ая|ой|ую) операци\p{L}*|СВО|ВСУ|фронт[аеу]?|обстрел\p{L}*|ракетн(ый|ого|ым) удар\p{L}*|ударн(ые|ых) дрон\p{L}*|беспилотник\p{L}*.{0,20}(атак|сбит)\p{L}*|мобилизаци\p{L}*|линии? соприкосновени\p{L}*|военн(ые|ых) потер\p{L}*|war|airstrikes?|missile strikes?)([^\p{L}]|$)`)

// LooksLikeWar reports obvious war-related text.
// Figurative uses ("торговая война", "Звёздные войны", "войны консолей")
// are removed first; the LLM classifier still sees the full text.
func LooksLikeWar(text string) bool {
	return warRe.MatchString(notWarRe.ReplaceAllString(text, " "))
}

var notWarRe = regexp.MustCompile(`(?i)(торгов\p{L}*|тарифн\p{L}*|ценов\p{L}*|звёздн\p{L}*|звездн\p{L}*|консольн\p{L}*|браузерн\p{L}*|патентн\p{L}*)\s+войн\p{L}*|войн\p{L}*\s+(консолей|браузеров|цен|тарифов|патентов|стримингов\p{L}*|за таланты)|star wars|console wars|price wars?|trade wars?`)

// Fingerprint returns a normalised lowercase form used for lexical dedup.
func Fingerprint(text string) string {
	var b strings.Builder
	space := false
	for _, r := range strings.ToLower(text) {
		switch {
		case r == 'ё':
			b.WriteRune('е')
			space = false
		case isWordRune(r):
			b.WriteRune(r)
			space = false
		default:
			if !space {
				b.WriteByte(' ')
				space = true
			}
		}
	}
	return strings.TrimSpace(b.String())
}

func isWordRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'а' && r <= 'я') || (r >= '0' && r <= '9')
}

// Similarity is the Jaccard index of word shingles (bigrams) of two
// fingerprints. It is a cheap fallback when embeddings are unavailable and
// is also used to make sure two channels do not get the same wording.
func Similarity(a, b string) float64 {
	sa, sb := shingles(a), shingles(b)
	if len(sa) == 0 || len(sb) == 0 {
		return 0
	}
	inter := 0
	for k := range sa {
		if _, ok := sb[k]; ok {
			inter++
		}
	}
	union := len(sa) + len(sb) - inter
	return float64(inter) / float64(union)
}

func shingles(fp string) map[string]struct{} {
	words := strings.Fields(fp)
	out := map[string]struct{}{}
	if len(words) == 1 {
		out[words[0]] = struct{}{}
	}
	for i := 0; i+1 < len(words); i++ {
		out[stem(words[i])+" "+stem(words[i+1])] = struct{}{}
	}
	return out
}

// stem cuts Russian endings crudely so word forms match.
func stem(w string) string {
	r := []rune(w)
	if len(r) > 5 {
		return string(r[:len(r)-2])
	}
	return w
}
