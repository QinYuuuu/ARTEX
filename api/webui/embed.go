//go:build embedui

package webui

import (
	"embed"
	"io/fs"
	"net/http"
)

// dist contains the frontend exported to web/out and copied to api/webui/dist.
// all: includes Next's _next directory and other underscore-prefixed assets.
//
//go:embed all:dist
var dist embed.FS

// New serves the embedded frontend. Authentication belongs to the API routes.
func New() http.Handler {
	root, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	return newHandler(root)
}
