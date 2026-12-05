// Package frontend carries the built frontend (dist/, produced by `npm run
// build`) for the headless web server in cmd/web. The desktop app embeds the
// same files itself, from main.go. It does not compile until dist/ exists.
package frontend

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// Dist is the contents of dist/, rooted at index.html.
func Dist() (fs.FS, error) {
	return fs.Sub(dist, "dist")
}
