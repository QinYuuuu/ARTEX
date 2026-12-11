//go:build embedui

package webui

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEmbeddedFrontendAssets(t *testing.T) {
	root, err := fs.Sub(dist, "dist")
	require.NoError(t, err)
	var asset string
	require.NoError(t, fs.WalkDir(root, "_next", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && asset == "" && (strings.HasSuffix(path, ".js") || strings.HasSuffix(path, ".css")) {
			asset = path
		}
		return nil
	}))
	require.NotEmpty(t, asset, "embedui must include _next assets")
	for requestPath, file := range map[string]string{"/": "index.html", "/" + asset: asset} {
		want, err := fs.ReadFile(root, file)
		require.NoError(t, err)
		w := httptest.NewRecorder()
		New().ServeHTTP(w, httptest.NewRequest(http.MethodGet, requestPath, nil))
		require.Equal(t, http.StatusOK, w.Code)
		require.Equal(t, want, w.Body.Bytes())
	}
}
