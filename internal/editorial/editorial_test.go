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

	// Minimal intervals between regular posts: eDNews 30 min, others unchanged.
	assert.Equal(t, 30*time.Minute, byID(ps, "ednews").MinInterval())
	assert.Equal(t, 35*time.Minute, byID(ps, "edtech").MinInterval())
	assert.Equal(t, 40*time.Minute, byID(ps, "edai").MinInterval())

	// eDNews: a regular post 25 min after the previous one waits, after 30 min it may go.
	news := byID(ps, "ednews")
	noon := msk(t, 12, 0)
	ok, why := Gate{Now: noon, LastPublished: noon.Add(-25 * time.Minute)}.Allows(news, false)
	assert.False(t, ok)
	assert.Equal(t, "min interval", why)
	ok, _ = Gate{Now: noon, LastPublished: noon.Add(-30 * time.Minute)}.Allows(news, false)
	assert.True(t, ok)
	// Urgent posts skip the regular interval (only the 5 min urgent gap applies).
	ok, _ = Gate{Now: noon, LastPublished: noon.Add(-10 * time.Minute)}.Allows(news, true)
	assert.True(t, ok)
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
	require.Len(t, d.Choices, 2)
	assert.Equal(t, "ednews", d.Choices[0].ChannelID)
	assert.Equal(t, "edtech", d.Choices[1].ChannelID)
	assert.False(t, d.Urgent)

	a := analysis()
	a.Channels = map[string]ChannelFit{"edai": {Fit: 0.1}}
	assert.Equal(t, "no matching channel", Route(a, defaults(t), 2).Reject)
}

func TestClamp(t *testing.T) {
	a := Analysis{Importance: 3, Humor: -1, Urgency: "asap", Channels: map[string]ChannelFit{"x": {Fit: 7}}}
	a.Clamp()
	assert.Equal(t, 1.0, a.Importance)
	assert.Equal(t, 0.0, a.Humor)
	assert.Equal(t, UrgencyNormal, a.Urgency)
	assert.Equal(t, 1.0, a.Channels["x"].Fit)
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
	assert.NotContains(t, withoutDashRule(sys), "—")

	w := WriterSystemPrompt(byID(ps, "edtech"))
	assert.Contains(t, w, "eDTech")
	assert.Contains(t, w, "Тема войны запрещена")
	assert.NotContains(t, withoutDashRule(w), "—", "only the rule line may mention the em dash")

	u := WriterUserPrompt(WriterInput{Analysis: Analysis{Headline: "Заголовок", Facts: []string{"факт"}}, OtherVersions: []string{"версия для другого канала"}, Feedback: []string{"убери тире"}})
	assert.Contains(t, u, "факт")
	assert.Contains(t, u, "версия для другого канала")
	assert.Contains(t, u, "убери тире")

	assert.Contains(t, DuplicateUserPrompt("новость", []string{"кандидат"}), "кандидат")
	assert.NotEmpty(t, ImagePrompt("Заголовок", "описание"))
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
