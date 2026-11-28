package lang

import "testing"

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"": RU, "ru": RU, "RU": RU, "de": RU, "english": RU,
		"en": EN, "EN": EN, "\ten": EN, "en-US": EN, "en_GB": EN,
	} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPrefix(t *testing.T) {
	if Prefix("ru") != "" || Prefix("") != "" || Prefix("en") != "/en" {
		t.Fatal("unexpected prefixes")
	}
}
