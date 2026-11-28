// Package votes counts idea votes, one per client per idea, persisted to a
// single JSON file. Client addresses are stored only as salted hashes.
package votes

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"
)

var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,99}$`)

// ErrInvalidSlug is returned for slugs that are not idea slugs.
var ErrInvalidSlug = errors.New("votes: invalid slug")

type state struct {
	Salt  string                     `json:"salt"`
	Ideas map[string]map[string]bool `json:"ideas"` // slug -> voter hash -> true
}

// Store keeps all votes in memory and writes the file on every change.
type Store struct {
	path string
	mu   sync.Mutex
	st   state
}

// Open loads path or starts empty when the file does not exist.
func Open(path string) (*Store, error) {
	s := &Store{path: path, st: state{Ideas: map[string]map[string]bool{}}}
	raw, err := os.ReadFile(path) //nolint:gosec // operator-configured path
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("votes: read: %w", err)
	default:
		if err := json.Unmarshal(raw, &s.st); err != nil {
			return nil, fmt.Errorf("votes: decode: %w", err)
		}
		if s.st.Ideas == nil {
			s.st.Ideas = map[string]map[string]bool{}
		}
	}
	if s.st.Salt == "" {
		b := make([]byte, 16)
		if _, err := rand.Read(b); err != nil {
			return nil, fmt.Errorf("votes: salt: %w", err)
		}
		s.st.Salt = hex.EncodeToString(b)
	}
	return s, nil
}

// ValidSlug reports whether slug looks like an idea slug.
func ValidSlug(slug string) bool { return slugPattern.MatchString(slug) }

// Vote records a vote from voter for slug. It returns the vote count and
// whether this voter had already voted (in which case nothing changes).
func (s *Store) Vote(slug, voter string) (count int, already bool, err error) {
	if !ValidSlug(slug) {
		return 0, false, ErrInvalidSlug
	}
	h := s.hash(voter)
	s.mu.Lock()
	defer s.mu.Unlock()
	voters := s.st.Ideas[slug]
	if voters == nil {
		voters = map[string]bool{}
		s.st.Ideas[slug] = voters
	}
	if voters[h] {
		return len(voters), true, nil
	}
	voters[h] = true
	if err := s.persist(); err != nil {
		delete(voters, h)
		return len(voters), false, err
	}
	return len(voters), false, nil
}

// Counts returns vote counts for all ideas.
func (s *Store) Counts() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]int, len(s.st.Ideas))
	for k, v := range s.st.Ideas {
		out[k] = len(v)
	}
	return out
}

func (s *Store) hash(voter string) string {
	sum := sha256.Sum256([]byte(s.st.Salt + "|" + voter))
	return hex.EncodeToString(sum[:12])
}

// persist writes the state atomically via a temp file and rename.
func (s *Store) persist() error {
	raw, err := json.Marshal(s.st)
	if err != nil {
		return fmt.Errorf("votes: encode: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o750); err != nil {
		return fmt.Errorf("votes: mkdir: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".votes-*.json")
	if err != nil {
		return fmt.Errorf("votes: temp: %w", err)
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("votes: write: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("votes: close: %w", err)
	}
	if err := os.Rename(tmp.Name(), s.path); err != nil {
		return fmt.Errorf("votes: rename: %w", err)
	}
	return nil
}
