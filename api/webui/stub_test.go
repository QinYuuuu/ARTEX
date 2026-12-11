//go:build !embedui

package webui

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDevelopmentPlaceholder(t *testing.T) {
	w := httptest.NewRecorder()
	New().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Equal(t, "前端未内嵌到此二进制（开发用 next dev；发布用 -tags embedui 构建）\n", w.Body.String())
}
