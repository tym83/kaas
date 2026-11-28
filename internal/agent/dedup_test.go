package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDuplicateIdeas(t *testing.T) {
	existing := []IdeaRef{
		{Slug: "sleeping-volumes", Title: "Засыпающие тома"},
		{Slug: "price-aware-cluster", Title: "Кластер, который читает биржу электричества"},
		{Slug: "server-passport", Title: "Паспорт б/у сервера"},
	}
	cases := []struct {
		title, slug string
		dup         bool
	}{
		{"Засыпающие тома для тенантов", "dormant-volumes", true},
		{"Кластер читает биржу электричества", "power-exchange", true},
		{"Что-то новое", "server-passport", true},
		{"Паспорт серверов б/у", "hw-passport", true},
		{"Биржа GPU для университетов", "gpu-exchange-for-universities", false},
		{"Отладчик сети для KubeVirt", "kubevirt-net-debugger", false},
	}
	for _, c := range cases {
		if _, got := Duplicate(c.title, c.slug, existing); got != c.dup {
			t.Errorf("Duplicate(%q, %q) = %v, want %v", c.title, c.slug, got, c.dup)
		}
	}
}

func TestLoadIdeas(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("2026-11-26-sleeping-volumes.md", "---\ntitle: \"Засыпающие тома\"\nslug: sleeping-volumes\n---\n")
	write("2026-11-26-sleeping-volumes.en.md", "---\ntitle: \"Sleeping volumes\"\nslug: sleeping-volumes\n---\n")
	write("_index.md", "---\ntitle: Идеи\n---\n")
	got := LoadIdeas(dir, filepath.Join(dir, "missing"))
	if len(got) != 1 || got[0].Title != "Засыпающие тома" || got[0].Slug != "sleeping-volumes" {
		t.Fatalf("LoadIdeas = %+v", got)
	}
}
