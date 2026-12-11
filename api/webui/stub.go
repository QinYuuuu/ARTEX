//go:build !embedui

package webui

import "net/http"

// New returns the development placeholder when the frontend is not embedded.
// Run the frontend with `cd web && npm run dev`, or use build.sh to embed it.
func New() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "前端未内嵌到此二进制（开发用 next dev；发布用 -tags embedui 构建）", http.StatusNotFound)
	})
}
