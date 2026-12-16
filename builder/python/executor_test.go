package python

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestExecPython runs a real Python script end-to-end: it must read params from
// stdin JSON and the mirrored env var, then print — verifying the whole script
// param-passing path. Falls back to uv if python3 cannot run.
func TestExecPython(t *testing.T) {
	interp := "python3"
	// A version manager's shim may be on PATH without a configured Python.
	if err := exec.CommandContext(t.Context(), interp, "--version").Run(); err != nil {
		path, err := exec.CommandContext(t.Context(), "uv", "python", "find", "3").Output()
		if err != nil {
			t.Skipf("python3 unavailable and uv could not find Python 3: %v", err)
		}
		interp = strings.TrimSpace(string(path))
	}
	code := `import json,sys,os
a = json.load(sys.stdin)
print("stdin_target=" + a["target"])
print("env_target=" + os.environ.get("TOOL_TARGET",""))
print("port=" + str(a["port"]))
`
	dir := t.TempDir()
	out, err := Execute(t.Context(), interp, Script{
		Key: "test", Code: code, WorkingDir: dir, Timeout: 10 * time.Second,
		Stdin: []byte(`{"target":"example.com","port":8080}`), Env: []string{"TOOL_TARGET=example.com"},
	})
	require.NoError(t, err)
	for _, want := range []string{"stdin_target=example.com", "env_target=example.com", "port=8080"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}

	out, err = Execute(t.Context(), interp, Script{Key: "slow", Code: "import time; time.sleep(5)", WorkingDir: dir, Timeout: time.Millisecond})
	require.NoError(t, err)
	require.Contains(t, out, "[超时终止]")
	files, err := os.ReadDir(filepath.Join(dir, ".tools"))
	require.NoError(t, err)
	require.Empty(t, files)
}
