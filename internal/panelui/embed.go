// Package panelui holds the panel's browser UI, embedded into the Go
// binary. It is its own package, beside internal/panel, because a go:embed
// pattern cannot reach outside its own package directory; the server that
// serves it is internal/panel. See ADR 0305 (which supersedes the location
// part of ADR 0268).
package panelui

import (
	"embed"
	"io/fs"
)

//go:embed ui/index.html ui/icons.svg ui/css ui/js
var files embed.FS

// FS is the UI rooted at internal/panelui/ui: "index.html", "css/base.css",
// "js/main.js" and so on.
func FS() fs.FS {
	sub, err := fs.Sub(files, "ui")
	if err != nil {
		// "ui" is a valid path, so fs.Sub cannot fail.
		panic(err)
	}
	return sub
}
