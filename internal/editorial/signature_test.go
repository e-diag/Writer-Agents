package editorial

import "testing"

func TestWithSignatureLink(t *testing.T) {
	p := Profile{Chat: "@ediagNews", Signature: "eDNews"}
	link := "<a href=\"https://t.me/ediagNews\">eDNews</a>"
	cases := map[string]string{
		"<b>Заголовок</b>\n\nТекст.\n\neDNews": "<b>Заголовок</b>\n\nТекст.\n\n" + link,
		"<b>Заголовок</b>\n\nТекст.":           "<b>Заголовок</b>\n\nТекст.\n\n" + link,
		"Текст.\n\n" + link:                    "Текст.\n\n" + link,
		"Текст.\n\neDNews\n":                   "Текст.\n\n" + link,
	}
	for in, want := range cases {
		if got := WithSignatureLink(in, p); got != want {
			t.Errorf("in %q: got %q want %q", in, got, want)
		}
		if got := WithSignatureLink(want, p); got != want {
			t.Errorf("not idempotent: %q", got)
		}
	}
	tech := Profile{Chat: "@eD_Tech_News", Signature: "eDTech"}
	if got := WithSignatureLink("Текст.", tech); got != "Текст.\n\n<a href=\"https://t.me/eD_Tech_News\">eDTech</a>" {
		t.Errorf("edtech: %q", got)
	}
}
