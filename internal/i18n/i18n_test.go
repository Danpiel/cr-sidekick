package i18n

import (
	"regexp"
	"strings"
	"testing"
)

// untranslated are the English texts that read the same in Russian.
var untranslated = map[string]bool{"app.guild": true}

func TestEveryTextHasBothLanguages(t *testing.T) {
	for k := range en {
		if !untranslated[k] && ru[k] == "" {
			t.Errorf("no Russian for %q", k)
		}
	}
	for k := range ru {
		switch {
		case strings.HasPrefix(k, "s:"), strings.HasPrefix(k, "format."), strings.HasSuffix(k, ".few"):
			continue
		}
		if en[k] == "" {
			t.Errorf("Russian %q has no English", k)
		}
	}
}

var verbs = regexp.MustCompile(`%[sd]`)

func TestTranslationsKeepFormatVerbs(t *testing.T) {
	for k, r := range ru {
		e, ok := en[k]
		if strings.HasPrefix(k, "s:") {
			e, ok = strings.TrimPrefix(k, "s:"), true
		}
		if strings.HasSuffix(k, ".few") {
			e, ok = en[strings.TrimSuffix(k, ".few")+".many"]
		}
		if !ok {
			continue
		}
		if got, want := strings.Join(verbs.FindAllString(r, -1), ""), strings.Join(verbs.FindAllString(e, -1), ""); got != want {
			t.Errorf("%q: Russian has %q, English %q", k, got, want)
		}
	}
}

func TestPatternsAreTranslated(t *testing.T) {
	for _, p := range patterns {
		if ru["s:"+p] == "" {
			t.Errorf("no Russian for pattern %q", p)
		}
	}
}

func TestT(t *testing.T) {
	if got := T("ru", "app.update", "1.2.3"); got != "Обновить до 1.2.3" {
		t.Errorf("T = %q", got)
	}
	if got := T("ru", "app.guild"); got != "Chain Reaction" {
		t.Errorf("fallback to English = %q", got)
	}
	if got := T("de", "nav.logs"); got != "Combat logs" {
		t.Errorf("unknown language = %q", got)
	}
	if got := T("en", "no.such.key"); got != "no.such.key" {
		t.Errorf("missing key = %q", got)
	}
}

func TestSentence(t *testing.T) {
	for _, c := range []struct{ lang, in, want string }{
		{"en", "Recording your combat log.", "Recording your combat log."},
		{"ru", "Recording your combat log.", "Записываем ваш лог боя."},
		{"ru", "Your 1h 20m session is on Chronicle.", "Ваша сессия длиной 1h 20m на Chronicle."},
		{"ru", "Can't reach Chronicle. Retrying in 30s…", "Chronicle недоступен. Повтор через 30s…"},
		{"ru", "Added 3 automatically detected WoW folders.", "Добавлено найденных папок WoW: 3."},
		{"ru", "Something nobody translated.", "Something nobody translated."},
		{"ru", "", ""},
	} {
		if got := Sentence(c.lang, c.in); got != c.want {
			t.Errorf("Sentence(%s, %q) = %q, want %q", c.lang, c.in, got, c.want)
		}
	}
}

func TestPlural(t *testing.T) {
	for n, want := range map[int]string{1: "1 событие", 2: "2 события", 5: "5 событий", 11: "11 событий", 21: "21 событие", 104: "104 события"} {
		if got := N("ru", n, "unit.events"); got != want {
			t.Errorf("N(ru, %d) = %q, want %q", n, got, want)
		}
	}
	if got := N("en", 1, "unit.events"); got != "1 event" {
		t.Errorf("N(en, 1) = %q", got)
	}
	if got := N("en", 4, "unit.events"); got != "4 events" {
		t.Errorf("N(en, 4) = %q", got)
	}
}
