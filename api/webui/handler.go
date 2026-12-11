// Package webui serves the static frontend and its embedui build variant.
package webui

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

func newHandler(root fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" {
			p = "index.html"
		}
		// Serve exact assets, exported route directories, then flat HTML pages.
		// Unknown paths fall back to the SPA entry point.
		for _, candidate := range []string{p, p + "/index.html", p + ".html"} {
			if serveFileIfExists(w, r, root, candidate) {
				return
			}
		}
		http.ServeFileFS(w, r, root, "index.html")
	})
}

func serveFileIfExists(w http.ResponseWriter, r *http.Request, fsys fs.FS, name string) bool {
	f, err := fsys.Open(name)
	if err != nil {
		return false
	}
	st, statErr := f.Stat()
	_ = f.Close()
	if statErr != nil || st.IsDir() {
		return false
	}
	http.ServeFileFS(w, r, fsys, name)
	return true
}
