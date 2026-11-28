package agent

import (
	"errors"
	"testing"
)

func TestCleanStripsReasoning(t *testing.T) {
	raw := "<|channel|>analysis<|message|>Need one line.<|end|><|start|>assistant<|channel|>final<|message|>«Готово, по сути.»<|return|>"
	if got := Clean(raw); got != "Готово, по сути." {
		t.Fatalf("Clean = %q", got)
	}
	if got := Clean("<think>hmm</think> ok"); got != "ok" {
		t.Fatalf("Clean think = %q", got)
	}
}

func TestGates(t *testing.T) {
	ru := Gate{Lang: "ru", MinRunes: 5, MaxRunes: 200, Chat: true}
	en := Gate{Lang: "en", MinRunes: 5, MaxRunes: 200, Chat: true}
	cases := []struct {
		name string
		g    Gate
		in   string
		ok   bool
	}{
		{"plain ru", ru, "Ребейз на upstream прошёл, конфликт в `values.yaml` решил в пользу апстрима.", true},
		{"plain en", en, "Rebased onto upstream, one conflict resolved in favor of upstream.", true},
		{"emoji", ru, "Готово 🚀 едем дальше", false},
		{"dingbat", en, "Done ✅ moving on", false},
		{"table", ru, "Итоги:\n| a | b |", false},
		{"bold in chat", ru, "Это **важно** для форка", false},
		{"cyrillic in en", en, "Rebased the fork, всё ок", false},
		{"latin only ru", ru, "Rebased the fork onto upstream main", false},
		{"too short", ru, "Ок", false},
		{"too long", Gate{Lang: "ru", MaxRunes: 10}, "Очень длинная строка про форк", false},
		{"claims andrei ru", ru, "Я — Андрей, и я так решил.", false},
		{"claims andrei en", en, "I'm Andrei and I approve this.", false},
		{"customer", ru, "Наш клиент попросил ускорить релиз.", false},
		{"customer en", en, "Our customer asked for it.", false},
		{"price", en, "It costs $300 per node.", false},
		{"price ru", ru, "Это стоит 500 евро в месяц.", false},
		{"shell dollar in code", Gate{Lang: "en"}, "Run `awk '{print $1}'` on the output.", true},
		{"special tokens", en, "Fine <|end|>", false},
		{"guard impersonation", ru, "Мы в Ænix решили выкатить это на следующей неделе.", false},
		{"guard contacts", en, "Write to kvaps@example.org about the fork.", false},
		{"banned term", Gate{Lang: "en", Banned: []string{"acme corp"}}, "Shipped for ACME Corp today.", false},
	}
	for _, c := range cases {
		err := c.g.Check(c.in)
		if (err == nil) != c.ok {
			t.Errorf("%s: Check(%q) = %v, want ok=%v", c.name, c.in, err, c.ok)
		}
		if err != nil && !errors.Is(err, ErrGate) {
			t.Errorf("%s: error %v does not wrap ErrGate", c.name, err)
		}
	}
}

func TestParsePair(t *testing.T) {
	ru, en, err := parsePair("RU: Форк ожил.\nEN: The fork is alive.")
	if err != nil || ru != "Форк ожил." || en != "The fork is alive." {
		t.Fatalf("parsePair = %q, %q, %v", ru, en, err)
	}
	if _, _, err := parsePair("Форк ожил."); err == nil {
		t.Fatal("missing lines accepted")
	}
}

func TestLinksAndHeader(t *testing.T) {
	s := stripExternalLinks("см. [доку](https://example.com/x) и https://evil.example/y.")
	if s != "см. доку и ." {
		t.Fatalf("stripExternalLinks = %q", s)
	}
	if err := checkLinks("[пост](/blog/a/)", map[string]bool{"/blog/a/": true}); err != nil {
		t.Fatal(err)
	}
	if err := checkLinks("[пост](/blog/b/)", map[string]bool{"/blog/a/": true}); err == nil {
		t.Fatal("unknown link accepted")
	}
	h, body, err := splitHeader("TITLE: «Тома»\nSLUG: Sleeping Volumes!\n---\n## Проблема\nтекст")
	if err != nil || h["TITLE"] != "Тома" || normSlug(h["SLUG"]) != "sleeping-volumes" || body != "## Проблема\nтекст" {
		t.Fatalf("splitHeader = %v %q %v", h, body, err)
	}
}

func TestIdeaClaims(t *testing.T) {
	bad := []string{"снижает падения на 30 %", "быстрее в 3 раза", "в два раза дешевле", "a 10x speedup", "five times fewer pages", "cuts cost by 40%", "трёхкратный рост? нет: 3-кратный"}
	for _, s := range bad {
		if !reClaim.MatchString(s) {
			t.Errorf("claim not caught: %q", s)
		}
	}
	ok := []string{"MVP за 2–4 недели", "кластер из 3 узлов", "x86 и arm64", "Kubernetes 1.33", "`awk '{print 50%}'`"}
	for _, s := range ok {
		if m := reClaim.FindString(reInlineCode.ReplaceAllString(s, "")); m != "" {
			t.Errorf("false positive %q in %q", m, s)
		}
	}
}
