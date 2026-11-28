// Package site embeds the built Hugo site (site/public).
//
// Build it first with `make site` (or `make site-fixtures`); a clean checkout
// only contains public/.gitkeep and serves 404s.
package site

import (
	"embed"
	"io/fs"
)

//go:embed all:public
var public embed.FS

// Public returns the built site rooted at public/.
func Public() fs.FS {
	sub, err := fs.Sub(public, "public")
	if err != nil {
		panic(err) // "public" is a literal embedded directory
	}
	return sub
}
