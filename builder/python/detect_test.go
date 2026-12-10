package python

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDetectPreferenceAndMissing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses Unix executable names")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	require.Empty(t, Detect())
	require.NoError(t, os.WriteFile(filepath.Join(dir, "python"), nil, 0o755))
	require.Equal(t, filepath.Join(dir, "python"), Detect())
	require.NoError(t, os.WriteFile(filepath.Join(dir, "python3"), nil, 0o755))
	require.Equal(t, filepath.Join(dir, "python3"), Detect())
}
