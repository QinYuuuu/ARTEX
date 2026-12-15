package traffic

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLegacyFiles(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	rel := "example/GET/1"
	require.NoError(t, os.MkdirAll(filepath.Join(dir, rel), 0o755))
	for name, open := range map[string]func(string) (io.ReadCloser, error){
		"request.http": s.OpenLegacyRequest, "response.http": s.OpenLegacyResponse,
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, rel, name), []byte(name), 0o600))
		f, err := open(rel)
		require.NoError(t, err)
		data, err := io.ReadAll(f)
		require.NoError(t, f.Close())
		require.NoError(t, err)
		require.Equal(t, name, string(data))
		for _, bad := range []string{"../outside", dir, "missing"} {
			f, err := open(bad)
			require.Error(t, err)
			require.Nil(t, f)
		}
	}
	request, err := s.ReadLegacyRequest(rel)
	require.NoError(t, err)
	require.Equal(t, "request.http", string(request))
	response, err := s.ReadLegacyResponse(rel)
	require.NoError(t, err)
	require.Equal(t, "response.http", string(response))
	_, err = s.ReadLegacyResponse("../bad")
	require.Error(t, err)
}
