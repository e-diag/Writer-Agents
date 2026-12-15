package policy

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDetectAd(t *testing.T) {
	cases := []struct {
		name    string
		text    string
		buttons bool
		ad      bool
	}{
		{"insideads footer", "ПОЛУЧАЙ БОНУСЫ ЗА РЕГИСТРАЦИЮ - предложение исчезает через несколько часов! 🌟\n\n📢 Даже небольшой Telegram-канал может зарабатывать на рекламе в Inside!", true, true},
		{"erid label", "Лучший VPN для белых списков.\nРеклама. ООО Ромашка, ИНН 7701234567, erid: 2SDnjc7abc1", false, true},
		{"vpn promo", "🔥 Скидка 20% на первую покупку по ссылке, промокод EDIAG", true, true},
		{"plain news", "Япония подняла ключевую ставку до 1%. Это максимум за 31 год.", false, false},
		{"news about ads market", "Рынок рекламы в Telegram вырос на 30% за год, сообщает Telemetr.", false, false},
		{"news with button only", "Apple представила новые AirPods с датчиком температуры.", true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := DetectAd(c.text, c.buttons)
			assert.Equal(t, c.ad, got.IsAd(), "score %d reasons %v", got.Score, got.Reasons)
		})
	}
}

func TestLooksLikeWar(t *testing.T) {
	assert.True(t, LooksLikeWar("ВСУ атаковали Белгородскую область"))
	assert.True(t, LooksLikeWar("Ночью беспилотники атаковали НПЗ"))
	assert.True(t, LooksLikeWar("Объявлена частичная мобилизация"))
	assert.False(t, LooksLikeWar("Госдума приняла закон о маркировке ИИ-контента"))
	assert.False(t, LooksLikeWar("Вышел трейлер новых «Звёздных войн»"), "film titles should not trigger the cheap filter")
	assert.False(t, LooksLikeWar("США и Китай: торговая война обостряется, пошлины выросли до 50%"))
	assert.False(t, LooksLikeWar("Вышли «Звёздные войны: Андор» 3 сезон"))
	assert.True(t, LooksLikeWar("Торговая война и обстрел порта"))
	assert.False(t, LooksLikeWar("Выборы в США: Трамп и демократы спорят о налогах"))
}

func TestSanitizeRemovesForbiddenPunctuation(t *testing.T) {
	in := "🇯🇵 Япония: ключевая ставка — 1%. Рубль упадёт до 85 за доллар через 1,5–2 месяца…\n\n❤️ — это плохо\n🗿 – а можно и нам?"
	out := Sanitize(in)
	assert.NotContains(t, out, "—")
	assert.NotContains(t, out, "–")
	assert.NotContains(t, out, "…")
	assert.Contains(t, out, "1,5-2 месяца")
	assert.Contains(t, out, "❤️ это плохо")
	assert.Contains(t, out, "ставка, 1%", "sentence already has a colon, so the dash becomes a comma")
	assert.Contains(t, Sanitize("Том Холланд — о браке с Зендеей."), "Том Холланд: о браке")
	assert.Equal(t, "Ну и дела.", Sanitize("Ну и дела..."))
}

func TestCheckStyle(t *testing.T) {
	vs := CheckStyle("Это не просто телефон, а настоящий компьютер.", 500)
	require.Len(t, vs, 1)
	assert.Equal(t, "ne_a", vs[0].Rule)
	assert.True(t, HasBlocking(vs))

	vs = CheckStyle("Это прогноз, а не утверждённый план.", 500)
	require.Len(t, vs, 1, "mirror form, ediagAI/794")
	assert.Equal(t, "ne_a", vs[0].Rule)
	assert.Empty(t, CheckStyle("Суд перенесли на май, а ответчик подал апелляцию.", 500))

	vs = CheckStyle("<b>Заголовок</b>\nТекст — с тире…", 500)
	rules := []string{}
	for _, v := range vs {
		rules = append(rules, v.Rule)
	}
	assert.ElementsMatch(t, []string{"dash", "ellipsis"}, rules)
	assert.False(t, HasBlocking(vs), "dashes are fixed by Sanitize")

	vs = CheckStyle(strings.Repeat("а", 120), 100)
	assert.Equal(t, "length", vs[0].Rule)

	vs = CheckStyle("<b>broken", 100)
	assert.Equal(t, "html", vs[0].Rule)
}

func TestValidateHTML(t *testing.T) {
	assert.NoError(t, ValidateHTML(`<b>Жирный</b> и <a href="https://example.com">ссылка</a> &amp; <blockquote>цитата</blockquote>`))
	assert.Error(t, ValidateHTML(`<div>нет</div>`))
	assert.Error(t, ValidateHTML(`<b><i>x</b></i>`))
	assert.Error(t, ValidateHTML(`5 < 6`))
	assert.Error(t, ValidateHTML(`<a>без ссылки</a>`))
	assert.Equal(t, "a & b", PlainText("<b>a</b> &amp; b"))
	assert.Equal(t, "Tom &amp; Jerry", FixAmpersands("Tom & Jerry"))
	assert.Equal(t, "a &amp; b", FixAmpersands("a &amp; b"))
}

func TestBoldFirstLine(t *testing.T) {
	got := BoldFirstLine("Япония подняла ставку\n\nЭто максимум за 31 год.")
	assert.Equal(t, "<b>Япония подняла ставку</b>\n\nЭто максимум за 31 год.", got)
	assert.NoError(t, ValidateHTML(got))
	assert.NotContains(t, got, "&lt;", "the bold tags stay real HTML")
	assert.Equal(t, got, BoldFirstLine(got))

	already := "<b>🤖 Уже жирный заголовок</b>\n\nДальше текст."
	assert.Equal(t, already, BoldFirstLine(already))

	partial := BoldFirstLine("<b>iPhone 18 Pro</b>: камера и цена")
	assert.Equal(t, "<b>iPhone 18 Pro: камера и цена</b>", partial)
	assert.NoError(t, ValidateHTML(partial))

	escaped := EscapeHTML("<b>Заголовок</b>")
	assert.Equal(t, "&lt;b&gt;Заголовок&lt;/b&gt;", escaped)
	assert.NotContains(t, BoldFirstLine("Заголовок"), "&lt;b&gt;")
}

func TestStripSourcePromotion(t *testing.T) {
	in := `Подробнее в <a href="https://t.me/othernews/123">канале</a> @othernews и https://t.me/othernews. Наш @ediagNews.`
	out := StripSourcePromotion(in, []string{"ediagNews"})
	assert.NotContains(t, out, "t.me")
	assert.NotContains(t, out, "@othernews")
	assert.Contains(t, out, "канале")
	assert.Contains(t, out, "@ediagNews")
	assert.Equal(t, "Закон заработает в марте.", StripSourcePromotion("Закон заработает в марте, подробнее у @othernews.", nil))
	assert.Equal(t, "Факт.", StripSourcePromotion("Факт. Источник: @othernews", nil)[:len("Факт.")])
}

func TestSimilarity(t *testing.T) {
	a := Fingerprint("Apple представила iPhone 18 Pro с новой камерой и ценой от 999 долларов")
	b := Fingerprint("Apple представила iPhone 18 Pro: новая камера, цена от 999 долларов")
	c := Fingerprint("В Москве открылась новая станция метро на Большой кольцевой линии")
	assert.Greater(t, Similarity(a, b), 0.3)
	assert.Less(t, Similarity(a, c), 0.1)
	assert.Equal(t, 1.0, Similarity(a, a))
	assert.Equal(t, 0.0, Similarity("", a))
}

func TestTrimToLimit(t *testing.T) {
	text := "Первое предложение про новость. Второе предложение с деталями. Третье очень длинное предложение которое не влезет."
	out := TrimToLimit(text, 70)
	assert.LessOrEqual(t, len([]rune(PlainText(out))), 70)
	assert.True(t, strings.HasSuffix(out, "."))
	assert.Equal(t, "short", TrimToLimit("short", 100))
}
