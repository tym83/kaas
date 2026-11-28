// Package topics embeds the curated seed list of blog topics. Each entry
// carries the facts the post may rely on and the only sources it may cite.
package topics

import (
	_ "embed"
	"encoding/json"
)

// Topic is one blog seed.
type Topic struct {
	ID      string   `json:"id"`
	Slug    string   `json:"slug"`
	TitleRU string   `json:"title_ru"`
	TitleEN string   `json:"title_en"`
	Tags    []string `json:"tags"`
	Notes   string   `json:"notes"`
	Sources []string `json:"sources"`
}

//go:embed topics.json
var raw []byte

// All returns the seed list.
func All() ([]Topic, error) {
	var t []Topic
	if err := json.Unmarshal(raw, &t); err != nil {
		return nil, err
	}
	return t, nil
}
