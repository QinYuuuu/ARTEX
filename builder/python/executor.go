package python

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// Script describes one invocation and borrows the caller's input and environment.
type Script struct {
	Key        string
	Code       string
	WorkingDir string
	Stdin      []byte
	Env        []string
	Timeout    time.Duration
}

// Execute runs a temporary script in the session directory. Exit and timeout
// notes are part of the tool output, while setup failures are returned as errors.
func Execute(ctx context.Context, interp string, script Script) (string, error) {
	toolsDir := filepath.Join(script.WorkingDir, ".tools")
	if err := os.MkdirAll(toolsDir, 0o755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(toolsDir, script.Key+"-*.py")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.WriteString(script.Code); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}

	runCtx, cancel := context.WithTimeout(ctx, script.Timeout)
	defer cancel()
	c := exec.CommandContext(runCtx, interp, tmp)
	c.Dir = script.WorkingDir
	c.Env = append(os.Environ(), script.Env...)
	c.Stdin = bytes.NewReader(script.Stdin)
	out, err := c.CombinedOutput()
	body := string(out)
	if runCtx.Err() == context.DeadlineExceeded {
		body += "\n... [超时终止] ..."
	} else if err != nil {
		body += "\n[exit: " + err.Error() + "]"
	}
	return body, nil
}
