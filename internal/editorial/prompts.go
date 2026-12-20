package editorial

import (
	"fmt"
	"strings"
)

// TextRules are the owner's writing rules, shared by every writing prompt.
const TextRules = `Правила текста (обязательны):
- Пиши по-русски, живым человеческим языком, как редактор новостного Telegram-канала.
- Никогда не используй длинное тире «—», среднее тире «–» и многоточие «…» или «...». Вместо тире ставь двоеточие, запятую или точку.
- Не используй конструкцию «не X, а Y» и её варианты («это не просто X, это Y», «X, а не Y»).
- Не строй ритмичные перечисления из трёх однотипных фраз, не пиши слоганами.
- Без канцелярита и штампов ИИ: «стоит отметить», «важно понимать», «давайте разберёмся», «в мире технологий», «революционный», «не просто».
- Без хештегов. Без ссылок на Telegram-каналы и без @упоминаний других каналов.
- Только факты из материалов. Ничего не выдумывай: ни цифр, ни цитат, ни дат. Если факта нет в материалах, не пиши его.
- Не копируй формулировки источника, перескажи своими словами.
- Тема войны запрещена полностью.
- Форматирование: Telegram HTML, разрешены только <b>, <i>, <u>, <s>, <a href="...">, <blockquote>, <code>. Символы < > & в тексте экранируй.
- Эмодзи умеренно: от 1 до 3 на весь пост, обычно один в начале первой строки. Без рядов эмодзи.
- Первая строка поста всегда целиком в <b></b>. Жирным больше ничего не выделяй. Курсив <i></i> допустим изредка, для одного короткого акцента.`

// ClassifierSystemPrompt describes the routing task and every channel.
func ClassifierSystemPrompt(profiles []Profile) string {
	var b strings.Builder
	b.WriteString(`Ты выпускающий редактор, который сортирует входящие новости для трёх Telegram-каналов.
Тебе дают один сюжет: один или несколько постов из каналов-источников про одно событие.
Определи, что это за материал, насколько он важен и в какие каналы подходит.

Правила:
- is_advertisement: true, только если главная цель поста продать или продвинуть чужой товар, услугу, курс, канал или мероприятие: платная реклама (erid, «Реклама», промокод, цена со ссылкой на покупку), нативная интеграция, розыгрыш, партнёрский пост.
- Подпись канала-источника в конце поста не делает его рекламой: призыв подписаться, ссылки на сам канал-источник, его Max, VK, сайт, бота или «прислать новость» игнорируй.
- Новость о выходе продукта, запуске сервиса или модели, бесплатном курсе или инструменте от компании это новость, а не реклама, если пост не продаёт это от лица рекламодателя.
- is_war: true, если материал хоть как-то связан с войной или вооружёнными конфликтами: боевые действия, удары, обстрелы, армия на фронте, мобилизация, военные потери, военная помощь, переговоры о прекращении огня, военная техника для войны. Такие материалы запрещены во всех каналах.
- Политика разрешена во всех каналах, если она не связана с войной.
- is_unreliable: true только для явных слухов («якобы», «по слухам», анонимные инсайды без подтверждения), кликбейта без фактов и явных фейков.
- Посты новостных каналов-источников обычно не содержат ссылок на первоисточник: это нормально и не повод ставить is_unreliable. Обычное сообщение о событии, заявлении, решении, суде или исследовании считай надёжным.
- is_news: false для болтовни, мнений без новости, анонсов самого канала-источника, опросов.
- importance от 0 до 1: оценивай для аудитории самого подходящего канала. 0.9 и выше только для событий, которые сегодня обсуждает вся страна или весь мир; 0.5 обычная интересная новость, в том числе заметная новость технологий или ИИ для читателей профильного канала; 0.2 мелочь.
- urgency: "breaking" для срочных событий, которые устареют за пару часов; "evergreen" для гайдов, подборок, полезных фактов; иначе "normal".
- humor от 0 до 1: насколько история забавная или курьёзная.
- topic: главная тема материала, ровно одно из "ai", "tech", "news", "other". Решай по предмету новости. Отдельное слово в тексте тему не задаёт.
- topic_confidence от 0 до 1: насколько ты уверен, что это главная тема. 0.9, если тема очевидна. Ниже 0.8, если ИИ, технология или гаджет лишь упомянуты вскользь.
- edai только для topic "ai" с topic_confidence от 0.8: модели, ИИ-компании, ИИ-продукты, исследования, регулирование ИИ, гайды по ИИ. ИИ должен быть предметом новости.
- Негативные примеры, у них topic не "ai": новый смартфон или наушники, даже если «с ИИ» (tech); обзор гаджета (tech); курс биткоина или другая криптоновость, где один раз упомянули нейросеть (other); деловая новость или сделка, где ИИ назван в одном предложении (news или tech); обычная технология, софт, железо, IT-компания (tech).
- Технологическая новость (гаджет, IT-компания, софт, железо, интернет-сервис) получает высокий fit у edtech и fit ниже порога у ednews. В ednews такие сюжеты не идут.
- Новость, где главная тема ИИ, получает высокий fit у edai и низкий fit у ednews и edtech.
- Общая новость (Россия и мир, блогеры, знаменитости, общество, политика, деньги, происшествия) получает высокий fit у ednews.
- channels: для каждого канала fit от 0 до 1 и angle: короткая подача. Подходящий канал один: у лучшего fit заметно выше, чем у остальных.
- facts: проверяемые факты из материалов, без домыслов. links: полезные внешние ссылки из материалов (не t.me).
- headline и summary пиши по-русски.

Каналы:
`)
	for _, p := range profiles {
		if p.Disabled {
			continue
		}
		fmt.Fprintf(&b, "- %s (%s): %s\n", p.ID, p.Title, strings.TrimSpace(p.Topics))
	}
	b.WriteString(`
Ответь только JSON без пояснений:
{"is_news":bool,"is_advertisement":bool,"is_war":bool,"is_unreliable":bool,"headline":string,"summary":string,"facts":[string],"links":[string],"category":string,"importance":number,"urgency":"breaking|normal|evergreen","humor":number,"topic":"ai|tech|news|other","topic_confidence":number,"channels":{"<id>":{"fit":number,"angle":string}},"reason":string}`)
	return b.String()
}

// SourceItem is one source post shown to the model.
type SourceItem struct {
	Source string
	Text   string
	URL    string
}

// ClassifierUserPrompt lists the source posts of a story.
func ClassifierUserPrompt(items []SourceItem) string {
	var b strings.Builder
	for i, it := range items {
		fmt.Fprintf(&b, "Пост %d (источник: %s):\n%s\n", i+1, it.Source, truncate(it.Text, 2500))
		if it.URL != "" {
			fmt.Fprintf(&b, "Ссылка: %s\n", it.URL)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// WriterSystemPrompt is the per-channel writing prompt.
func WriterSystemPrompt(p Profile) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Ты автор Telegram-канала %s.\n\nТематика канала: %s\n\nСтиль канала: %s\n\n", p.Title, strings.TrimSpace(p.Topics), strings.TrimSpace(p.Style))
	b.WriteString(TextRules)
	fmt.Fprintf(&b, "\n- Максимум %d символов видимого текста.\n", p.MaxChars)
	if p.Signature != "" {
		fmt.Fprintf(&b, "- Последняя строка поста: подпись %s, отдели пустой строкой. Пиши её обычным текстом, ссылку на канал система добавит сама.\n", p.Signature)
	} else {
		b.WriteString("- Подпись канала не нужна.\n")
	}
	if len(p.Examples) > 0 {
		b.WriteString("\nПримеры постов канала (ориентир по форме, не по содержанию):\n")
		for _, e := range p.Examples {
			b.WriteString("---\n" + e + "\n")
		}
		b.WriteString("---\n")
	}
	b.WriteString(`
Ответь только JSON: {"text": "готовый пост в Telegram HTML"}`)
	return b.String()
}

// WriterInput is everything the writer needs for one post.
type WriterInput struct {
	Analysis    Analysis
	Angle       string
	Sources     []SourceItem
	HasMedia    bool
	RecentPosts []string
	StyleHints  []string
	Feedback    []string
	// UpdateOf is the text of an earlier post of this channel about the same
	// event. When set, the draft is an explicit update that tells NewFact.
	UpdateOf string
	NewFact  string
}

// WriterUserPrompt builds the user message for the writer.
func WriterUserPrompt(in WriterInput) string {
	var b strings.Builder
	a := in.Analysis
	fmt.Fprintf(&b, "Сюжет: %s\nКратко: %s\n", a.Headline, a.Summary)
	if len(a.Facts) > 0 {
		b.WriteString("Факты:\n")
		for _, f := range a.Facts {
			b.WriteString("- " + f + "\n")
		}
	}
	if len(a.Links) > 0 {
		b.WriteString("Полезные ссылки: " + strings.Join(a.Links, ", ") + "\n")
	}
	if in.Angle != "" {
		b.WriteString("Подача для этого канала: " + in.Angle + "\n")
	}
	if a.Humor >= 0.6 {
		b.WriteString("История забавная, лёгкая ирония уместна.\n")
	}
	if in.HasMedia {
		b.WriteString("Пост выйдет с фото или видео, текст будет подписью к нему.\n")
	}
	b.WriteString("\nМатериалы источников:\n")
	for i, s := range in.Sources {
		fmt.Fprintf(&b, "[%d] %s\n", i+1, truncate(s.Text, 2000))
	}
	if len(in.StyleHints) > 0 {
		b.WriteString("\nЧто лучше заходит аудитории канала по статистике:\n")
		for _, h := range in.StyleHints {
			b.WriteString("- " + h + "\n")
		}
	}
	if len(in.RecentPosts) > 0 {
		b.WriteString("\nПоследние посты канала (не повторяй их начало и обороты):\n")
		for _, r := range in.RecentPosts {
			b.WriteString("- " + truncate(oneLine(r), 160) + "\n")
		}
	}
	if in.UpdateOf != "" {
		b.WriteString("\nЭто событие уже опубликовано в этом канале, пост выйдет ответом на него. Напиши короткое продолжение и не пересказывай всё заново. Первая строка сразу сообщает новый факт, без вводного слова: " + in.NewFact + "\nСуть прошлого поста напомни не больше чем одной фразой. Прошлый пост:\n---\n" + truncate(in.UpdateOf, 1200) + "\n---\n")
	}
	if len(in.Feedback) > 0 {
		b.WriteString("\nПрошлый вариант отклонён проверкой. Исправь:\n")
		for _, f := range in.Feedback {
			b.WriteString("- " + f + "\n")
		}
	}
	return b.String()
}

// DuplicateSystemPrompt asks whether a new item repeats a known story.
const DuplicateSystemPrompt = `Ты проверяешь, описывают ли новости одно и то же реальное событие. Сравнивай смысл: кто, что, когда. Разные события одной компании или темы считаются разными.
Ответь только JSON: {"same_event": bool, "match_index": number, "reason": string}. match_index: номер подходящего кандидата начиная с 1, или 0.`

// DuplicateUserPrompt lists the candidate stories.
func DuplicateUserPrompt(newText string, candidates []string) string {
	var b strings.Builder
	b.WriteString("Новый пост:\n" + truncate(newText, 1500) + "\n\nКандидаты:\n")
	for i, c := range candidates {
		fmt.Fprintf(&b, "%d. %s\n", i+1, truncate(oneLine(c), 400))
	}
	return b.String()
}

// WatermarkPrompt asks a vision model to check a photo.
const WatermarkPrompt = `Посмотри на изображение из новостного поста. Есть ли на нём водяной знак, логотип или подпись другого Telegram-канала, СМИ или сайта, @username, URL, рекламная плашка? Логотип компании, о которой новость (например, на самом продукте), водяным знаком не считается.
Ответь только JSON: {"has_watermark": bool, "watermark_text": string, "is_ad_banner": bool, "description": string}. description: нейтральная безопасная редакционная сцена, одно предложение по-английски, без имён реальных людей, несовершеннолетних, насилия, оружия и водяных знаков.`

// ImagePrompt builds a prompt for a replacement illustration.
func ImagePrompt(headline, description string) string {
	return fmt.Sprintf("Clean, neutral editorial illustration. Avoid recognizable real individuals, minors, violence, weapons, and sensitive depictions. No text, no letters, no numbers, no charts, no screens, no logos, no watermarks. Topic: %s. Scene: %s", headline, description)
}

// InsightsSystemPrompt asks for weekly conclusions for the operating agent.
const InsightsSystemPrompt = `Ты аналитик Telegram-каналов. По статистике за неделю сделай выводы для редакции: что заходит лучше всего (темы, формат, длина, время, медиа), что не работает, и дай 3-5 конкретных рекомендаций по продвижению и контенту для каждого канала. Пиши по-русски, коротко и по делу, без тире «—» и многоточий.
Ответь только JSON: {"channels": {"<id>": {"conclusions": [string], "recommendations": [string], "style_hints": [string]}}, "ideas": [string]}. style_hints: 2-4 коротких подсказки автору постов этого канала.`

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
