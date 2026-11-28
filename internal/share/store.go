// Package share stores chat answers that visitors chose to share.
// Each answer is a small JSON file on a volume, addressed by a random id.
package share

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tym83/kaas/internal/lang"
)

const (
	// IDLength is the number of base62 characters in a share id.
	IDLength = 10
	// MaxAnswerBytes caps the stored answer.
	MaxAnswerBytes = 8 << 10
	// MaxQuestionBytes caps the stored question.
	MaxQuestionBytes = 2 << 10

	alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
)

var (
	// ErrNotFound is returned when no answer exists for an id.
	ErrNotFound = errors.New("share: not found")
	// ErrInvalid is returned for malformed ids or empty input.
	ErrInvalid = errors.New("share: invalid input")

	idPattern = regexp.MustCompile(`^[0-9A-Za-z]{10}$`)
)

// Entry is one shared answer.
type Entry struct {
	ID       string `json:"id"`
	Question string `json:"question"`
	Answer   string `json:"answer"`
	// Lang is the page language the answer was shared from ("ru" or "en").
	// Entries saved before the site became bilingual have none: Russian.
	Lang    string    `json:"lang,omitempty"`
	Created time.Time `json:"created"`
}

// Store keeps entries as <dir>/<id>.json.
type Store struct {
	dir string
	now func() time.Time
}

// NewStore creates the directory if needed.
func NewStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("share: create dir: %w", err)
	}
	return &Store{dir: dir, now: time.Now}, nil
}

// ValidID reports whether id has the share id shape.
func ValidID(id string) bool { return idPattern.MatchString(id) }

// Save stores a question and answer shared from page language l and returns
// the new entry. Inputs are trimmed and truncated to their caps on a rune
// boundary; l is normalized to a supported language.
func (s *Store) Save(question, answer, l string) (Entry, error) {
	question = truncate(strings.TrimSpace(question), MaxQuestionBytes)
	answer = truncate(strings.TrimSpace(answer), MaxAnswerBytes)
	if question == "" || answer == "" {
		return Entry{}, ErrInvalid
	}
	data := Entry{Question: question, Answer: answer, Lang: lang.Normalize(l), Created: s.now().UTC()}
	for range 5 {
		id, err := newID()
		if err != nil {
			return Entry{}, err
		}
		data.ID = id
		raw, err := json.Marshal(data)
		if err != nil {
			return Entry{}, fmt.Errorf("share: encode: %w", err)
		}
		f, err := os.OpenFile(s.path(id), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return Entry{}, fmt.Errorf("share: create: %w", err)
		}
		if _, err := f.Write(raw); err != nil {
			_ = f.Close()
			return Entry{}, fmt.Errorf("share: write: %w", err)
		}
		if err := f.Close(); err != nil {
			return Entry{}, fmt.Errorf("share: close: %w", err)
		}
		return data, nil
	}
	return Entry{}, errors.New("share: could not allocate a unique id")
}

// Get loads an entry by id.
func (s *Store) Get(id string) (Entry, error) {
	if !ValidID(id) {
		return Entry{}, ErrInvalid
	}
	raw, err := os.ReadFile(s.path(id))
	if errors.Is(err, os.ErrNotExist) {
		return Entry{}, ErrNotFound
	}
	if err != nil {
		return Entry{}, fmt.Errorf("share: read: %w", err)
	}
	var e Entry
	if err := json.Unmarshal(raw, &e); err != nil {
		return Entry{}, fmt.Errorf("share: decode: %w", err)
	}
	e.Lang = lang.Normalize(e.Lang)
	return e, nil
}

func (s *Store) path(id string) string { return filepath.Join(s.dir, id+".json") }

func newID() (string, error) {
	var b strings.Builder
	limit := big.NewInt(int64(len(alphabet)))
	for range IDLength {
		n, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return "", fmt.Errorf("share: random: %w", err)
		}
		b.WriteByte(alphabet[n.Int64()])
	}
	return b.String(), nil
}

// truncate cuts s to at most n bytes without splitting a rune.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
