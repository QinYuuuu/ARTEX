// Package python locates the configured host's Python executable.
package python

import "os/exec"

// Detect preserves the python3-before-python lookup order. It does not run Python.
func Detect() string {
	for _, name := range []string{"python3", "python"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	return ""
}
