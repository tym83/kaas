package share

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestRecordGet(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e, err := s.Record("  почему etcd без лидера?  ", "Потому что кворум потерян.", "", "safe")
	if err != nil {
		t.Fatal(err)
	}
	if !ValidID(e.ID) {
		t.Fatalf("bad id %q", e.ID)
	}
	got, err := s.Get(e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Question != "почему etcd без лидера?" || got.Answer != "Потому что кворум потерян." || got.Lang != "ru" {
		t.Fatalf("unexpected entry %+v", got)
	}
}

func TestRecordRejectsEmpty(t *testing.T) {
	s, _ := NewStore(t.TempDir())
	if _, err := s.Record(" ", "a", "ru", "safe"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("want ErrInvalid, got %v", err)
	}
	if _, err := s.Record("q", "", "ru", "safe"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("want ErrInvalid, got %v", err)
	}
}

func TestAnswerCap(t *testing.T) {
	s, _ := NewStore(t.TempDir())
	long := strings.Repeat("я", MaxAnswerBytes) // 2 bytes per rune
	e, err := s.Record("q", long, "ru", "safe")
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Answer) > MaxAnswerBytes || !utf8.ValidString(e.Answer) {
		t.Fatalf("answer not capped cleanly: %d bytes", len(e.Answer))
	}
}

func TestGetValidation(t *testing.T) {
	s, _ := NewStore(t.TempDir())
	for _, id := range []string{"", "../../etc", "short", "abcdefghij1", "abc-efghij"} {
		if _, err := s.Get(id); !errors.Is(err, ErrInvalid) {
			t.Errorf("id %q: want ErrInvalid, got %v", id, err)
		}
	}
	if _, err := s.Get("AAAAAAAAAA"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestIDsUnique(t *testing.T) {
	s, _ := NewStore(t.TempDir())
	seen := map[string]bool{}
	for range 200 {
		e, err := s.Record("q", "a", "ru", "safe")
		if err != nil {
			t.Fatal(err)
		}
		if seen[e.ID] {
			t.Fatalf("duplicate id %s", e.ID)
		}
		seen[e.ID] = true
	}
}

func TestRecordLang(t *testing.T) {
	s, _ := NewStore(t.TempDir())
	for in, want := range map[string]string{"en": "en", "EN-us": "en", "ru": "ru", "fr": "ru"} {
		e, err := s.Record("q", "a", in, "safe")
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.Get(e.ID)
		if err != nil || got.Lang != want {
			t.Fatalf("lang %q: got %q (%v)", in, got.Lang, err)
		}
	}
}

func TestGetLegacyEntryWithoutLang(t *testing.T) {
	dir := t.TempDir()
	s, _ := NewStore(dir)
	raw := `{"id":"AbCdEfGh12","question":"q","answer":"a","created":"2026-11-25T10:00:00Z"}`
	if err := os.WriteFile(filepath.Join(dir, "AbCdEfGh12.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := s.Get("AbCdEfGh12")
	if err != nil || e.Lang != "ru" {
		t.Fatalf("legacy entry %+v %v", e, err)
	}
}

func TestPublishFlow(t *testing.T) {
	s, _ := NewStore(t.TempDir())
	e, err := s.Record("q", "a", "ru", "safe")
	if err != nil {
		t.Fatal(err)
	}
	if !e.Server || e.Shared || e.Verdict != "safe" {
		t.Fatalf("recorded entry %+v", e)
	}
	if _, err := s.Public(e.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unpublished entry must not be public, got %v", err)
	}
	for range 2 { // publishing twice is fine
		if p, err := s.Publish(e.ID); err != nil || !p.Shared {
			t.Fatalf("publish: %+v %v", p, err)
		}
	}
	if p, err := s.Public(e.ID); err != nil || p.Answer != "a" {
		t.Fatalf("public: %+v %v", p, err)
	}
	if _, err := s.Publish("AAAAAAAAAA"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("publish missing: %v", err)
	}
}

func TestLegacyEntriesAreNotPublic(t *testing.T) {
	dir := t.TempDir()
	s, _ := NewStore(dir)
	raw := `{"id":"AbCdEfGh12","question":"q","answer":"forged","created":"2026-11-25T10:00:00Z"}`
	if err := os.WriteFile(filepath.Join(dir, "AbCdEfGh12.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Public("AbCdEfGh12"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("legacy entry is public: %v", err)
	}
	if _, err := s.Publish("AbCdEfGh12"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("legacy entry publishable: %v", err)
	}
}

func TestPrune(t *testing.T) {
	dir := t.TempDir()
	s, _ := NewStore(dir)
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now.Add(-48 * time.Hour) }
	old, _ := s.Record("old", "a", "ru", "safe")
	kept, _ := s.Record("old shared", "a", "ru", "safe")
	if _, err := s.Publish(kept.ID); err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return now }
	fresh, _ := s.Record("fresh", "a", "ru", "safe")
	n, err := s.Prune(24 * time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("pruned %d, %v", n, err)
	}
	if _, err := s.Get(old.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old unpublished entry kept: %v", err)
	}
	for _, id := range []string{kept.ID, fresh.ID} {
		if _, err := s.Get(id); err != nil {
			t.Fatalf("entry %s removed: %v", id, err)
		}
	}
}
