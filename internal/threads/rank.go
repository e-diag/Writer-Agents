package threads

import (
	"sort"
	"strings"
	"time"

	"github.com/timofey/newsroom/internal/policy"
)

// ChannelID is the only Telegram channel mirrored to Threads.
const ChannelID = "ednews"

// Candidate is one published eDNews post considered for the mirror.
type Candidate struct {
	PostID      int64
	StoryID     int64
	ChannelID   string
	Text        string
	Importance  float64
	Views       int
	Reactions   int
	Forwards    int
	PublishedAt time.Time
	ImageURL    string
	Link        string
}

// HasMetrics reports whether stored analytics contributed any engagement.
// Threads ranking no longer uses Telegram views: they correlate negatively
// with Threads views. The helper stays for callers that still inspect metrics.
func HasMetrics(c Candidate) bool {
	return c.Views > 0 || c.Reactions > 0 || c.Forwards > 0
}

// Score ranks a post for Threads. Telegram views are ignored. The score is a
// deterministic Threads-fit of the text plus the stored importance.
func Score(c Candidate, _ bool) float64 {
	return ThreadsFit(c.Text) + c.Importance
}

// ThreadsFit is a cheap keyword score from the 21-27 Dec Threads sample.
// Wallet, officials, and vivid non-fatal curiosities go up. Dry stats,
// narrow foreign laws, giveaways, private crime, and blogger squabbles go down.
func ThreadsFit(text string) float64 {
	t := foldTragedy(text)
	if t == "" {
		t = strings.ToLower(policy.PlainText(text))
	}
	score := 1.0
	score += 3 * hitCount(t, walletStems)
	score += 2 * hitCount(t, officialStems)
	score += 2 * hitCount(t, curiosityStems)
	score -= 3 * hitCount(t, flopStems)
	return score
}

var walletStems = []string{
	"цены", "цена", "цену", "цене", "ценам", "ценах", "ценой", "ценами",
	"тариф", "больничн", "пенси", "зарплат", "безработ",
	"налог", "жкх", "авто", "рубл", "кошел", "подорожа", "коммунал",
	"свет", "тепл", "отоплен",
}

var officialStems = []string{
	"путин", "песков", "мишустин", "собянин", "лавров", "медведев",
	"ликсутов", "сардаров", "президент", "министр", "мэр", "губернатор",
	"кремл", "госдум", "минздрав", "минцифр", "правительств",
}

var curiosityStems = []string{
	"медвед", "шатун", "орбит", "оливье", "поттер", "щелкунчик",
	"курьез", "необычн", "впервые", "рекорд", "акробат", "провал",
	"под земл", "газировк", "протеин",
}

var flopStems = []string{
	"mrbeast", "мистер бист", "мистербист",
	"опрос", "соцопрос", "статистик",
	"раздач", "розыгрыш",
	"блогер", "фонд",
	"украл", "украла", "краж", "мошенник",
	"штат флорид", "штат техас", "в великобритании запрет",
}

func hitCount(text string, stems []string) float64 {
	n := 0.0
	for _, stem := range stems {
		if strings.Contains(stem, " ") {
			if strings.Contains(text, stem) {
				n++
			}
			continue
		}
		if hasUnnegatedStem(text, stem) || (stem == "mrbeast" && strings.Contains(text, stem)) {
			n++
		}
	}
	return n
}

// Select returns up to limit eDNews posts, best first. Stories listed in
// exclude were already mirrored and are skipped. Tragedies never enter the
// pool, so they cannot occupy an hourly slot. limit <= 0 means MaxPerDay.
func Select(in []Candidate, exclude map[int64]bool, limit int) []Candidate {
	if limit <= 0 {
		limit = MaxPerDay
	}
	var pool []Candidate
	for _, c := range in {
		if c.ChannelID != ChannelID {
			continue
		}
		if exclude != nil && exclude[c.StoryID] {
			continue
		}
		if IsTragedy(c.Text) {
			continue
		}
		pool = append(pool, c)
	}
	sort.SliceStable(pool, func(i, j int) bool {
		si, sj := Score(pool[i], false), Score(pool[j], false)
		if si != sj {
			return si > sj
		}
		if !pool[i].PublishedAt.Equal(pool[j].PublishedAt) {
			return pool[i].PublishedAt.After(pool[j].PublishedAt)
		}
		return pool[i].PostID > pool[j].PostID
	})
	if len(pool) > limit {
		pool = pool[:limit]
	}
	return pool
}
