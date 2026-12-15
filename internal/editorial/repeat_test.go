package editorial

import (
	"strings"
	"testing"
)

func TestEventSummary(t *testing.T) {
	a := Analysis{
		Headline: "⚡️ Valve засудят за монополию Steam.",
		Summary:  "Суд присяжных начнётся 17 мая 2027 года 🎮",
		Facts:    []string{"Комиссия 30%", "Истцы: Epic Games, EA", "", "f4", "f5", "f6", "f7"},
	}
	got := EventSummary(a)
	if strings.ContainsAny(got, "⚡🎮") {
		t.Fatalf("emoji left: %q", got)
	}
	for _, want := range []string{"Valve засудят за монополию Steam", "17 мая 2027", "30%", "Epic Games"} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q missing in %q", want, got)
		}
	}
	if strings.Contains(got, "f6") {
		t.Fatalf("only five facts expected: %q", got)
	}
}

func TestWriterUpdatePrompt(t *testing.T) {
	p := WriterUserPrompt(WriterInput{UpdateOf: "старый пост", NewFact: "суд вынес решение"})
	for _, want := range []string{"суд вынес решение", "старый пост", "ответом"} {
		if !strings.Contains(p, want) {
			t.Fatalf("%q missing in update prompt", want)
		}
	}
	if strings.Contains(p, "Обновление") {
		t.Fatal("update prompt must not ask for an Обновление prefix")
	}
	if strings.Contains(WriterUserPrompt(WriterInput{}), "новый факт") {
		t.Fatal("regular prompt must not ask for an update")
	}
}

func TestRepeatUserPrompt(t *testing.T) {
	p := RepeatUserPrompt("A text", "B text", "post\ntext")
	if !strings.Contains(p, "A text") || !strings.Contains(p, "B text") || !strings.Contains(p, "post text") {
		t.Fatalf("bad prompt: %q", p)
	}
}
