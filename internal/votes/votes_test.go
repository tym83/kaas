package votes

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVoteDedupe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "votes.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	n, already, err := s.Vote("drbd-autopilot", "10.0.0.1")
	if err != nil || n != 1 || already {
		t.Fatalf("first vote: n=%d already=%v err=%v", n, already, err)
	}
	n, already, err = s.Vote("drbd-autopilot", "10.0.0.1")
	if err != nil || n != 1 || !already {
		t.Fatalf("repeat vote: n=%d already=%v err=%v", n, already, err)
	}
	n, _, _ = s.Vote("drbd-autopilot", "10.0.0.2")
	if n != 2 {
		t.Fatalf("second voter: n=%d", n)
	}
	n, already, _ = s.Vote("other-idea", "10.0.0.1")
	if n != 1 || already {
		t.Fatalf("same voter, other idea: n=%d already=%v", n, already)
	}

	// Persisted and reloaded; dedupe survives restart.
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if c := s2.Counts(); c["drbd-autopilot"] != 2 || c["other-idea"] != 1 {
		t.Fatalf("reloaded counts %v", c)
	}
	if _, already, _ := s2.Vote("drbd-autopilot", "10.0.0.2"); !already {
		t.Fatal("dedupe lost after reload")
	}

	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "10.0.0.1") {
		t.Fatal("raw IP stored on disk")
	}
}

func TestVoteInvalidSlug(t *testing.T) {
	s, _ := Open(filepath.Join(t.TempDir(), "votes.json"))
	for _, slug := range []string{"", "../x", "Upper", "a b", strings.Repeat("a", 101)} {
		if _, _, err := s.Vote(slug, "ip"); !errors.Is(err, ErrInvalidSlug) {
			t.Errorf("slug %q: want ErrInvalidSlug, got %v", slug, err)
		}
	}
}
