package pipeline

import (
	"strings"
	"testing"

	"github.com/timofey/newsroom/internal/editorial"
)

func match(id int64, sim float64, same bool, fact string, posts ...EventPost) EventMatch {
	return EventMatch{StoryID: id, Sim: sim, Posts: posts, Pair: PairVerdict{Same: same, NewFact: fact, Method: "test"}}
}

func TestDecideRepeat(t *testing.T) {
	ednews := EventPost{ID: 18, Channel: "ednews", Status: "published", Text: "старый пост"}
	edtech := EventPost{ID: 25, Channel: "edtech", Status: "published", Text: "пост eDTech"}
	edai := EventPost{ID: 30, Channel: "edai", Status: "scheduled", Text: "пост eDiag AI"}
	cases := []struct {
		name    string
		channel string
		own     []string
		matches []EventMatch
		want    string
	}{
		{"no candidates", "ednews", nil, nil, VerdictNew},
		{"close but different event", "ednews", nil, []EventMatch{match(90, 0.7, false, "", ednews)}, VerdictNew},
		{"same event already in channel (1417/1422)", "ednews", nil, []EventMatch{match(90, 0.78, true, "", ednews)}, VerdictRepeat},
		{"queued in channel counts too", "edai", nil, []EventMatch{match(5, 0.9, true, "", edai)}, VerdictRepeat},
		{"same channel with a new fact is an update", "ednews", nil, []EventMatch{match(90, 0.7, true, "Суд вынес решение", ednews)}, VerdictUpdate},
		{"only in another channel is allowed", "ednews", nil, []EventMatch{match(106, 0.8, true, "", edtech)}, VerdictCrossOK},
		{"event would exceed max channels", "edai", nil, []EventMatch{match(106, 0.8, true, "", edtech, ednews)}, VerdictRepeat},
		{"own other channel counts to the limit", "edai", []string{"ednews"}, []EventMatch{match(106, 0.8, true, "", edtech)}, VerdictRepeat},
		{"different first, same second (106/117)", "edtech", nil, []EventMatch{match(1, 0.8, false, "", ednews), match(106, 0.72, true, "", edtech)}, VerdictRepeat},
		{"same-channel match wins over cross", "ednews", nil, []EventMatch{match(106, 0.9, true, "", edtech), match(90, 0.7, true, "", ednews)}, VerdictRepeat},
		{"second update of one event is a repeat (ediagAI/797, /799)", "edai", nil, []EventMatch{
			match(132, 0.86, true, "к 2030 году ИИ освоит 80% профессий", EventPost{ID: 33, Channel: "edai", Status: "published"}),
			match(138, 0.77, true, "снижение цен", EventPost{ID: 38, Channel: "edai", Status: "published"}),
		}, VerdictRepeat},
		{"first update is still allowed next to a cross-channel post", "ednews", nil, []EventMatch{match(90, 0.7, true, "Суд вынес решение", ednews, edtech)}, VerdictUpdate},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := DecideRepeat(c.channel, c.own, c.matches, 2)
			if d.Verdict != c.want {
				t.Fatalf("verdict %q (%s), want %q", d.Verdict, d.Reason, c.want)
			}
			if d.Verdict == VerdictUpdate && (d.SamePost == nil || d.SamePost.ID != 18 || d.NewFact == "") {
				t.Fatalf("update must point at the earlier post with the new fact: %+v", d)
			}
			if d.Verdict == VerdictCrossOK && len(d.Others) == 0 {
				t.Fatal("cross-channel decision must pass the other versions to the writer")
			}
		})
	}
}

func TestCosine(t *testing.T) {
	if got := Cosine([]float32{1, 0}, []float32{1, 0}); got < 0.999 {
		t.Fatalf("identical vectors: %v", got)
	}
	if got := Cosine([]float32{1, 0}, []float32{0, 1}); got != 0 {
		t.Fatalf("orthogonal vectors: %v", got)
	}
	if got := Cosine(nil, []float32{1}); got != 0 {
		t.Fatalf("missing vector: %v", got)
	}
}

func TestEnsureUpdatePrefix(t *testing.T) {
	if got := EnsureUpdatePrefix("Суд перенесли на июнь."); !strings.HasPrefix(got, editorial.UpdatePrefix+" ") {
		t.Fatalf("prefix not added: %q", got)
	}
	in := "Обновление: суд перенесли на июнь."
	if got := EnsureUpdatePrefix(in); got != in {
		t.Fatalf("prefix added twice: %q", got)
	}
}
