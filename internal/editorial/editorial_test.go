package editorial

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func defaults(t *testing.T) []Profile {
	t.Helper()
	ps, err := LoadProfiles("", "Europe/Moscow")
	require.NoError(t, err)
	return ps
}

func byID(ps []Profile, id string) Profile {
	for _, p := range ps {
		if p.ID == id {
			return p
		}
	}
	return Profile{}
}

func TestDefaultProfiles(t *testing.T) {
	ps := defaults(t)
	require.Len(t, ps, 3)
	assert.Equal(t, "@ediagNews", byID(ps, "ednews").Chat)
	assert.Equal(t, "@eD_Tech_News", byID(ps, "edtech").Chat)
	assert.Equal(t, "@ediagAI", byID(ps, "edai").Chat)
	for _, p := range ps {
		assert.Equal(t, "08:00", p.Window.Start, p.ID)
		assert.Equal(t, "22:00", p.Window.End, p.ID)
		assert.Equal(t, "Europe/Moscow", p.Timezone)
		all := p.Topics + p.Style + strings.Join(p.Examples, "\n")
		assert.NotContains(t, all, "—", "profile %s contains an em dash", p.ID)
		assert.NotContains(t, all, "…", p.ID)
		assert.NotContains(t, strings.ToLower(p.Topics+p.Style), "без политики", p.ID)
		assert.NotContains(t, strings.ToLower(p.Topics+p.Style), "не обсуждается политика", p.ID)
	}
	assert.Contains(t, strings.ToLower(byID(ps, "ednews").Topics), "политик", "politics is allowed in eDNews")
	assert.Equal(t, "https://t.me/ediagNews/42", byID(ps, "ednews").PostLink(42))

	// Daily caps and minimum importance.
	assert.Equal(t, 36, byID(ps, "ednews").MaxPostsPerDay)
	assert.Equal(t, 24, byID(ps, "edtech").MaxPostsPerDay)
	assert.Equal(t, 20, byID(ps, "edai").MaxPostsPerDay)
	assert.Equal(t, 0.35, byID(ps, "ednews").MinImportance)
	assert.Equal(t, 0.45, byID(ps, "edtech").MinImportance)
	assert.Equal(t, 0.35, byID(ps, "edai").MinImportance)
}

func TestParseProfilesValidation(t *testing.T) {
	_, err := ParseProfiles([]byte("channels:\n- id: a\n"), "UTC")
	assert.Error(t, err)
	_, err = ParseProfiles([]byte("channels:\n- {id: a, chat: '@a'}\n- {id: a, chat: '@b'}\n"), "UTC")
	assert.Error(t, err)
	_, err = ParseProfiles([]byte("channels:\n- {id: a, chat: '@a', window: {start: '25:00', end: '20:00'}}\n"), "UTC")
	assert.Error(t, err)
}

func analysis() Analysis {
	return Analysis{
		IsNews: true, Headline: "Госдума приняла закон", Facts: []string{"закон принят в третьем чтении"},
		Importance: 0.7, Urgency: UrgencyNormal,
		Channels: map[string]ChannelFit{
			"ednews": {Fit: 0.9, Angle: "коротко"},
			"edtech": {Fit: 0.7, Angle: "что это значит для сервисов"},
			"edai":   {Fit: 0.6, Angle: "ИИ"},
		},
	}
}

func TestRoutePoliticsAllowedInEDNews(t *testing.T) {
	a := analysis()
	a.Category = "politics"
	a.Channels = map[string]ChannelFit{"ednews": {Fit: 0.9}}
	d := Route(a, defaults(t), 2)
	require.Empty(t, d.Reject)
	require.Len(t, d.Choices, 1)
	assert.Equal(t, "ednews", d.Choices[0].ChannelID)
}

func TestRouteWarRejectedEverywhere(t *testing.T) {
	a := analysis()
	a.IsWar = true
	d := Route(a, defaults(t), 3)
	assert.Equal(t, "war topic", d.Reject)
	assert.Empty(t, d.Choices)
}

func TestRouteHardRules(t *testing.T) {
	ps := defaults(t)
	a := analysis()
	a.IsAdvertisement = true
	assert.Equal(t, "advertisement", Route(a, ps, 2).Reject)
	a = analysis()
	a.IsUnreliable = true
	assert.NotEmpty(t, Route(a, ps, 2).Reject)
	a = analysis()
	a.IsNews = false
	assert.Equal(t, "not news", Route(a, ps, 2).Reject)
	a = analysis()
	a.Headline, a.Facts = "", nil
	assert.Equal(t, "no facts", Route(a, ps, 2).Reject)
}

func TestRouteCapsAndSorts(t *testing.T) {
	d := Route(analysis(), defaults(t), 2)
	require.Len(t, d.Choices, 1, "one event goes to one channel")
	assert.Equal(t, "ednews", d.Choices[0].ChannelID)
	assert.False(t, d.Urgent)

	a := analysis()
	a.Channels = map[string]ChannelFit{"edai": {Fit: 0.1}}
	assert.Equal(t, "no matching channel", Route(a, defaults(t), 2).Reject)
}

func TestRouteTopicSplit(t *testing.T) {
	ps := defaults(t)
	all := map[string]ChannelFit{
		"ednews": {Fit: 0.95, Angle: "коротко"},
		"edtech": {Fit: 0.9, Angle: "для читателя"},
		"edai":   {Fit: 0.92, Angle: "модели"},
	}

	ai := analysis()
	ai.Channels = all
	ai.Topic, ai.TopicConfidence = "AI", 0.91
	ai.Clamp()
	d := Route(ai, ps, 2)
	require.Len(t, d.Choices, 1)
	assert.Equal(t, "edai", d.Choices[0].ChannelID, "AI as the main subject goes to eDiag AI even if eDNews scores higher")

	low := ai
	low.TopicConfidence = 0.4
	low.Channels = map[string]ChannelFit{"edai": {Fit: 0.95}, "ednews": {Fit: 0.8}}
	d = Route(low, ps, 2)
	require.Len(t, d.Choices, 1)
	assert.Equal(t, "ednews", d.Choices[0].ChannelID, "low confidence does not open eDiag AI")

	mention := analysis()
	mention.Topic, mention.TopicConfidence = TopicNews, 0.9
	mention.Channels = map[string]ChannelFit{"edai": {Fit: 0.8, Angle: "упомянули ИИ"}, "ednews": {Fit: 0.85}}
	d = Route(mention, ps, 2)
	require.Len(t, d.Choices, 1)
	assert.Equal(t, "ednews", d.Choices[0].ChannelID, "a passing AI mention is not an eDiag AI story")

	tech := analysis()
	tech.Topic, tech.TopicConfidence = TopicTech, 0.93
	tech.Channels = all
	d = Route(tech, ps, 2)
	require.Len(t, d.Choices, 1)
	assert.Equal(t, "edtech", d.Choices[0].ChannelID, "a tech story goes to eDTech, not eDNews (ediagNews/1447)")

	gadget := analysis()
	gadget.Topic, gadget.TopicConfidence = TopicTech, 0.88
	gadget.Channels = map[string]ChannelFit{"ednews": {Fit: 0.95}, "edai": {Fit: 0.7}, "edtech": {Fit: 0.5}}
	assert.Equal(t, "no matching channel", Route(gadget, ps, 2).Reject, "tech does not fall through to eDNews when eDTech fit is too low")

	filler := analysis()
	filler.Topic, filler.TopicConfidence = TopicTech, 0.93
	filler.Importance = 0.40
	filler.Channels = map[string]ChannelFit{"edtech": {Fit: 0.95, Angle: "для читателя"}}
	assert.Equal(t, "no matching channel", Route(filler, ps, 2).Reject, "eDTech drops stories below min_importance 0.45")

	keep := filler
	keep.Importance = 0.45
	d = Route(keep, ps, 2)
	require.Len(t, d.Choices, 1)
	assert.Equal(t, "edtech", d.Choices[0].ChannelID)

	crypto := analysis()
	crypto.Topic, crypto.TopicConfidence = TopicOther, 0.86
	crypto.Channels = map[string]ChannelFit{"edai": {Fit: 0.75}, "ednews": {Fit: 0.7}}
	d = Route(crypto, ps, 2)
	require.Len(t, d.Choices, 1)
	assert.Equal(t, "ednews", d.Choices[0].ChannelID)
}

func TestClamp(t *testing.T) {
	a := Analysis{Importance: 3, Humor: -1, Urgency: "asap", Channels: map[string]ChannelFit{"x": {Fit: 7}}}
	a.Clamp()
	assert.Equal(t, 1.0, a.Importance)
	assert.Equal(t, 0.0, a.Humor)
	assert.Equal(t, UrgencyNormal, a.Urgency)
	assert.Equal(t, 1.0, a.Channels["x"].Fit)
	assert.Equal(t, "", a.Topic)

	b := Analysis{Topic: " AI ", TopicConfidence: 2}
	b.Clamp()
	assert.Equal(t, TopicAI, b.Topic)
	assert.Equal(t, 1.0, b.TopicConfidence)
}

func msk(t *testing.T, h, m int) time.Time {
	loc, err := time.LoadLocation("Europe/Moscow")
	require.NoError(t, err)
	return time.Date(2026, 12, 8, h, m, 0, 0, loc)
}

func TestClockWindow(t *testing.T) {
	p := byID(defaults(t), "ednews")
	c := ClockFor(p)
	assert.False(t, c.InWindow(msk(t, 7, 59)))
	assert.True(t, c.InWindow(msk(t, 8, 0)))
	assert.True(t, c.InWindow(msk(t, 21, 59)))
	assert.False(t, c.InWindow(msk(t, 22, 0)))
	assert.True(t, c.NextOpen(msk(t, 23, 0)).Equal(msk(t, 8, 0).AddDate(0, 0, 1)))
	assert.True(t, c.NextOpen(msk(t, 3, 0)).Equal(msk(t, 8, 0)))
	// The same instant in UTC is judged in Moscow time.
	assert.True(t, c.InWindow(msk(t, 12, 0).UTC()))

	over := Profile{Timezone: "Europe/Moscow", Window: Window{Start: "22:00", End: "02:00"}}
	oc := ClockFor(over)
	assert.True(t, oc.InWindow(msk(t, 23, 0)))
	assert.True(t, oc.InWindow(msk(t, 1, 0)))
	assert.False(t, oc.InWindow(msk(t, 12, 0)))
}

func TestPlanAndGate(t *testing.T) {
	ps := defaults(t)
	news := byID(ps, "ednews")
	night := msk(t, 3, 0)

	nb, bypass := Plan(news, night, 0.85, true)
	assert.True(t, bypass, "urgent important news goes out at night in eDNews")
	assert.True(t, nb.Equal(night))

	tech := byID(ps, "edtech")
	_, bypass = Plan(tech, night, 0.85, true)
	assert.False(t, bypass, "eDTech needs a higher urgent threshold")

	nb, bypass = Plan(news, night, 0.5, false)
	assert.False(t, bypass)
	assert.True(t, nb.Equal(msk(t, 8, 0)))

	g := Gate{Now: night}
	ok, why := g.Allows(news, false)
	assert.False(t, ok)
	assert.Equal(t, "outside window", why)
	ok, _ = g.Allows(news, true)
	assert.True(t, ok)

	g = Gate{Now: night, LastPublished: night.Add(-2 * time.Minute)}
	ok, why = g.Allows(news, true)
	assert.False(t, ok)
	assert.Equal(t, "urgent gap", why)

	noon := msk(t, 12, 0)
	g = Gate{Now: noon, LastPublished: noon.Add(-5 * time.Minute)}
	ok, why = g.Allows(news, false)
	assert.False(t, ok)
	assert.Equal(t, "min interval", why)

	g = Gate{Now: noon, PublishedToday: news.MaxPostsPerDay}
	ok, why = g.Allows(news, false)
	assert.False(t, ok)
	assert.Equal(t, "daily limit", why)

	g = Gate{Now: noon, LastPublished: noon.Add(-time.Hour), PublishedToday: 3}
	ok, _ = g.Allows(news, false)
	assert.True(t, ok)
}

func TestTTLFor(t *testing.T) {
	p := Profile{TTLHours: 6}
	assert.Equal(t, 3, TTLFor(p, UrgencyBreaking))
	assert.Equal(t, 6, TTLFor(p, UrgencyNormal))
	assert.Equal(t, 18, TTLFor(p, UrgencyEvergreen))
	assert.Equal(t, 2, TTLFor(Profile{TTLHours: 2}, UrgencyBreaking))
}

func TestPrompts(t *testing.T) {
	ps := defaults(t)
	sys := ClassifierSystemPrompt(ps)
	assert.Contains(t, sys, "ednews")
	assert.Contains(t, sys, "is_war")
	assert.Contains(t, sys, "Политика разрешена")
	assert.Contains(t, sys, "topic_confidence")
	assert.Contains(t, sys, "криптоновость")
	assert.Contains(t, sys, "edtech")
	assert.NotContains(t, withoutDashRule(sys), "—")
	news := byID(ps, "ednews")
	assert.Contains(t, news.Topics, "блогеры")
	assert.Contains(t, strings.ToLower(news.Topics), "искусственный интеллект")
	assert.Contains(t, strings.ToLower(news.Topics), "опрос")
	assert.Contains(t, news.Style, "❤️")
	assert.Contains(t, news.Style, "🗿")
	assert.Contains(t, strings.ToLower(news.Style), "трагед")
	assert.Contains(t, news.Style, "трагедиях и серьёзных происшествиях")
	tech := byID(ps, "edtech")
	assert.Contains(t, tech.Style, "<b>")
	assert.Contains(t, strings.ToLower(tech.Topics), "практичн")
	assert.Contains(t, strings.ToLower(tech.Topics), "моды")
	assert.Contains(t, strings.ToLower(tech.Topics), "аномал")
	assert.Contains(t, strings.ToLower(tech.Topics), "фанатские моды")
	assert.Contains(t, strings.ToLower(tech.Topics), "городского транспорта")
	ai := byID(ps, "edai")
	assert.Contains(t, strings.ToLower(ai.Style), "бенчмарк")
	assert.Contains(t, strings.ToLower(ai.Style), "опечатк")
	assert.Contains(t, news.Style, "<b>")
	assert.Contains(t, news.Examples[0], "<b>")

	w := WriterSystemPrompt(byID(ps, "edtech"))
	assert.Contains(t, w, "eDTech")
	assert.Contains(t, w, "Тема войны запрещена")
	assert.NotContains(t, withoutDashRule(w), "—", "only the rule line may mention the em dash")

	u := WriterUserPrompt(WriterInput{Analysis: Analysis{Headline: "Заголовок", Facts: []string{"факт"}}, Feedback: []string{"убери тире"}})
	assert.Contains(t, u, "факт")
	assert.Contains(t, u, "убери тире")
	assert.NotContains(t, u, "другого нашего канала")

	assert.Contains(t, DuplicateUserPrompt("новость", []string{"кандидат"}), "кандидат")
	img := ImagePrompt("Заголовок", "описание")
	assert.NotEmpty(t, img)
	assert.NotContains(t, strings.ToLower(img), "photorealistic")
	assert.Contains(t, strings.ToLower(img), "editorial illustration")
	assert.Contains(t, strings.ToLower(img), "recognizable real individuals")
	assert.Contains(t, strings.ToLower(img), "no text")
	assert.Contains(t, strings.ToLower(img), "no watermarks")
	assert.Contains(t, WatermarkPrompt, "нейтральная безопасная редакционная сцена")
	assert.Contains(t, WatermarkPrompt, "без имён реальных людей")
}

func withoutDashRule(s string) string {
	var keep []string
	for _, l := range strings.Split(s, "\n") {
		if !strings.Contains(l, "тире") {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n")
}

func TestHourlyGate(t *testing.T) {
	now := msk(t, 12, 0)
	for _, p := range defaults(t) {
		t.Run(p.ID, func(t *testing.T) {
			require.Equal(t, time.Hour, p.MinInterval())
			for _, tc := range []struct {
				gap    time.Duration
				urgent bool
				score  float64
				want   bool
			}{
				{time.Hour - time.Second, false, 1, false}, {time.Hour, false, 1, true}, {MinUrgentGap, true, p.UrgentMinImportance - .01, false}, {MinUrgentGap, true, p.UrgentMinImportance, true}, {MinUrgentGap - time.Second, true, 1, false},
			} {
				_, bypass := Plan(p, now, tc.score, tc.urgent)
				ok, _ := Gate{Now: now, LastPublished: now.Add(-tc.gap)}.Allows(p, bypass)
				assert.Equal(t, tc.want, ok, "%+v", tc)
			}
		})
	}
}
