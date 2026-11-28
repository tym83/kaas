package share

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSaveGet(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e, err := s.Save("  почему etcd без лидера?  ", "Потому что кворум потерян.")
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
	if got.Question != "почему etcd без лидера?" || got.Answer != "Потому что кворум потерян." {
		t.Fatalf("unexpected entry %+v", got)
	}
}

func TestSaveRejectsEmpty(t *testing.T) {
	s, _ := NewStore(t.TempDir())
	if _, err := s.Save(" ", "a"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("want ErrInvalid, got %v", err)
	}
	if _, err := s.Save("q", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("want ErrInvalid, got %v", err)
	}
}

func TestAnswerCap(t *testing.T) {
	s, _ := NewStore(t.TempDir())
	long := strings.Repeat("я", MaxAnswerBytes) // 2 bytes per rune
	e, err := s.Save("q", long)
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
		e, err := s.Save("q", "a")
		if err != nil {
			t.Fatal(err)
		}
		if seen[e.ID] {
			t.Fatalf("duplicate id %s", e.ID)
		}
		seen[e.ID] = true
	}
}
