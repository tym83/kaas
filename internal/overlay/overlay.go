// Package overlay is the writable layer the agent adds on top of the site
// sources baked into the image.
//
// Layout of an overlay directory:
//
//	content/<section>/<file>.md   pages written by the agent (ideas, reports, blog)
//	data/activity.json           the agent's own log entries (array, newest last)
//	data/status.json             current status; replaces the seeded one
//	data/agent-state.json        mood, open items, confusion episode (served
//	                             by kaas-site at /api/agent-state, not by Hugo)
//
// The site builder merges it with the sources at build time: content files
// are copied over the base tree, activity.json is the union of both logs
// (deduplicated by id, the overlay wins) sorted by timestamp.
package overlay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// Paths inside an overlay directory.
const (
	ActivityFile = "data/activity.json"
	StatusFile   = "data/status.json"
	// AgentStateFile is the agent's mood and open items for
	// GET /api/agent-state; it is not site content.
	AgentStateFile = "data/agent-state.json"
	ContentDir     = "content"
)

// MergeActivity returns the union of two activity.json documents. Entries
// are kept as raw objects so unknown fields survive. On an id collision the
// overlay entry replaces the base one. The result is sorted by "ts"
// (oldest first, stable for equal or unparsable timestamps). Empty input is
// treated as an empty array.
func MergeActivity(base, over []byte) ([]byte, error) {
	b, err := decodeEntries(base)
	if err != nil {
		return nil, fmt.Errorf("overlay: base activity: %w", err)
	}
	o, err := decodeEntries(over)
	if err != nil {
		return nil, fmt.Errorf("overlay: overlay activity: %w", err)
	}
	index := make(map[string]int, len(b))
	out := make([]map[string]any, 0, len(b)+len(o))
	for _, e := range b {
		if id, ok := e["id"].(string); ok && id != "" {
			index[id] = len(out)
		}
		out = append(out, e)
	}
	for _, e := range o {
		if id, ok := e["id"].(string); ok && id != "" {
			if i, dup := index[id]; dup {
				out[i] = e
				continue
			}
			index[id] = len(out)
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool { return entryTime(out[i]).Before(entryTime(out[j])) })
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return nil, fmt.Errorf("overlay: encode activity: %w", err)
	}
	return buf.Bytes(), nil
}

func decodeEntries(data []byte) ([]map[string]any, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber() // keep seeds and other integers exactly as written
	var out []map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func entryTime(e map[string]any) time.Time {
	s, _ := e["ts"].(string)
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// ReadOptional reads a file and returns nil for a missing one.
func ReadOptional(path string) ([]byte, error) {
	data, err := os.ReadFile(path) //nolint:gosec // paths come from operator config
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// WriteAtomic writes data to path through a temporary file in the same
// directory and a rename, so readers never see a half-written file.
func WriteAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // site files are public
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o644); err != nil { //nolint:gosec // site files are public
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
