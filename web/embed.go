// Package web embeds the built front-end (web/dist) so `steward serve`/`ui`
// ships the whole app as a single binary. Run `npm --prefix web run build`
// before `go build` to (re)generate dist.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var Dist embed.FS

// UI is the built front-end, or nil when it was not built.
func UI() fs.FS {
	sub, err := fs.Sub(Dist, "dist")
	if err != nil {
		return nil
	}
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		return nil
	}
	return sub
}
