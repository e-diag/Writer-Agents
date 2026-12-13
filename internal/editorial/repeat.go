package editorial

import (
	"strings"
	"unicode"
)

// EventSummary is a short normalized description of the event behind a
// story: headline, summary and key facts (who, what, where, numbers). Two
// sources telling the same event in different words give close summaries,
// which is what the repeat check compares.
func EventSummary(a Analysis) string {
	var parts []string
	if h := strings.TrimSpace(a.Headline); h != "" {
		parts = append(parts, strings.TrimRight(h, ". "))
	}
	if s := strings.TrimSpace(a.Summary); s != "" {
		parts = append(parts, strings.TrimRight(s, ". "))
	}
	for i, f := range a.Facts {
		if i == 5 {
			break
		}
		if f = strings.TrimSpace(f); f != "" {
			parts = append(parts, strings.TrimRight(f, ". "))
		}
	}
	return NormalizeEventText(strings.Join(parts, ". "))
}

// NormalizeEventText drops emoji, markup leftovers and extra spaces.
func NormalizeEventText(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), unicode.IsSpace(r):
			b.WriteRune(r)
		case strings.ContainsRune(".,:;%$€₽!?()-+/'\"«»#№", r):
			b.WriteRune(r)
		default:
			b.WriteRune(' ')
		}
	}
	return truncate(oneLine(b.String()), 1500)
}

// RepeatSystemPrompt asks whether a draft repeats an event we already have
// in a channel, and whether it adds a genuinely new fact.
const RepeatSystemPrompt = `Ты выпускающий редактор новостных Telegram-каналов и ищешь повторы. A: новый сюжет, который хотят опубликовать. B: сюжет, который уже вышел или стоит в очереди.
Одно событие: те же участники (кто), то же действие, решение или происшествие (что), то же место и время. Пересказ того же события другим источником, другими словами, с другими деталями или с другой стороны считается тем же событием. Разные события одной компании, человека или темы считаются разными (например, два разных иска, два разных релиза, новость и её последствия через несколько дней).
Если событие то же, проверь, есть ли в A существенный новый факт, которого нет в B: новые цифры итога, официальное подтверждение или опровержение, решение суда, новые пострадавшие, отставка. Подробности фона, цитаты, мнения и другие формулировки новым фактом не считаются.
Ответь только JSON: {"same_event": bool, "new_fact": string, "reason": string}. new_fact: одно короткое предложение с новым фактом или пустая строка. reason: до 15 слов.`

// RepeatUserPrompt shows both events to the model.
func RepeatUserPrompt(candidate, existing, existingPost string) string {
	var b strings.Builder
	b.WriteString("A (новый):\n" + truncate(candidate, 1500) + "\n\nB (уже есть):\n" + truncate(existing, 1500) + "\n")
	if existingPost != "" {
		b.WriteString("Текст вышедшего поста B:\n" + truncate(oneLine(existingPost), 900) + "\n")
	}
	return b.String()
}

// UpdatePrefix starts every post written as an update to an earlier one.
const UpdatePrefix = "Обновление:"
