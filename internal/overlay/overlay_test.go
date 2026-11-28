package overlay

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMergeActivity(t *testing.T) {
	base := []byte(`[
  {"id": "2026-11-24-0001", "ts": "2026-11-24T00:52:00+01:00", "what": "rebase", "seed": 743530538, "custom": {"x": 1}},
  {"id": "2026-11-24-0002", "ts": "2026-11-24T09:00:00+01:00", "what": "old text"}
]`)
	over := []byte(`[
  {"id": "2026-11-28-a001", "ts": "2026-11-28T10:00:00+01:00", "what": "агент", "generated": true},
  {"id": "2026-11-24-0002", "ts": "2026-11-24T09:00:00+01:00", "what": "replaced"},
  {"id": "2026-11-23-a001", "ts": "2026-11-23T08:00:00Z", "what": "earlier"}
]`)
	out, err := MergeActivity(base, over)
	if err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, e := range got {
		ids = append(ids, e["id"].(string))
	}
	if strings.Join(ids, ",") != "2026-11-23-a001,2026-11-24-0001,2026-11-24-0002,2026-11-28-a001" {
		t.Fatalf("order = %v", ids)
	}
	if got[2]["what"] != "replaced" {
		t.Fatalf("overlay did not win: %v", got[2])
	}
	if _, ok := got[1]["custom"]; !ok {
		t.Fatal("unknown fields dropped")
	}
	if !strings.Contains(string(out), `"seed": 743530538`) {
		t.Fatalf("integer reformatted:\n%s", out)
	}
	if !strings.Contains(string(out), "агент") {
		t.Fatal("non-ASCII text escaped")
	}
}

func TestMergeActivityEmpty(t *testing.T) {
	out, err := MergeActivity(nil, []byte("  "))
	if err != nil || strings.TrimSpace(string(out)) != "[]" {
		t.Fatalf("MergeActivity(empty) = %q, %v", out, err)
	}
	if _, err := MergeActivity([]byte("{"), nil); err == nil {
		t.Fatal("broken base accepted")
	}
}

func TestWriteAtomic(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a", "b.json")
	if err := WriteAtomic(p, []byte("1")); err != nil {
		t.Fatal(err)
	}
	if err := WriteAtomic(p, []byte("2")); err != nil {
		t.Fatal(err)
	}
	data, err := ReadOptional(p)
	if err != nil || string(data) != "2" {
		t.Fatalf("read back %q, %v", data, err)
	}
	entries, _ := os.ReadDir(filepath.Dir(p))
	if len(entries) != 1 {
		t.Fatalf("temporary files left: %v", entries)
	}
	if data, err := ReadOptional(p + ".missing"); data != nil || err != nil {
		t.Fatalf("missing file = %q, %v", data, err)
	}
}
