// Package uiassets embeds the built profile manager GUI (ui/dist, copied here by `make ui`).
// The copy is committed so that `go build` works without node; TestEmbeddedUIIsFresh fails when
// it no longer matches ui/ (rebuild with `make ui`).
package uiassets

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// FS returns the SPA with index.html at its root.
func FS() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	return sub
}
