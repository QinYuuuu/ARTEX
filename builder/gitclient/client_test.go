package gitclient

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
)

func TestRunIsolatesConfigAndAuthentication(t *testing.T) {
	c := NewClient()
	const remote = "https://example.invalid/skills.git"
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "test.injected")
	t.Setenv("GIT_CONFIG_VALUE_0", "inherited-secret")
	t.Setenv("GIT_DIR", "/nonexistent/inherited-repository")
	t.Setenv("ARTEX_TEST_TOKEN", "fixture-token")
	for _, tc := range []struct{ name, url, tokenEnv, want string }{
		{"anonymous", remote, "", ""},
		{"bearer", remote, "ARTEX_TEST_TOKEN", "Authorization: Bearer fixture-token"},
		{"basic takes precedence", "https://admin:secret@example.invalid/skills.git", "UNSET_TOKEN", "Authorization: Basic YWRtaW46c2VjcmV0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := c.Run(t.Context(), tc.url, tc.tokenEnv, t.TempDir(), "config", "--list")
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(out, "inherited-secret") {
				t.Fatal("inherited Git configuration was used")
			}
			if tc.want != "" && !strings.Contains(out, tc.want) {
				t.Fatal("missing expected authentication")
			}
			if tc.want == "" && strings.Contains(out, "extraheader") {
				t.Fatal("anonymous request inherited authentication")
			}
			for _, want := range []string{"credential.helper=", "http.followredirects=false", "core.hookspath="} {
				if !strings.Contains(out, want) {
					t.Fatalf("missing setting %q", want)
				}
			}
		})
	}
}

func TestRunErrorsAndCancellation(t *testing.T) {
	c := NewClient()
	const remote = "https://admin:fixture-secret@example.invalid/repo.git"
	if _, err := c.Run(t.Context(), remote, "", ""); err == nil {
		t.Fatal("empty command accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Run(ctx, remote, "", "", "--version"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	out, err := c.Run(t.Context(), remote, "", t.TempDir(), "rev-parse", "--verify", "HEAD")
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("Git error not preserved: %v", err)
	}
	if out != "" || strings.Contains(err.Error(), "fixture-secret") {
		t.Fatal("failed command leaked output or credentials")
	}
	for _, token := range []string{"", "bad\ntoken"} {
		t.Setenv("ARTEX_TEST_TOKEN", token)
		if _, err := c.Run(t.Context(), "https://example.invalid/repo", "ARTEX_TEST_TOKEN", "", "--version"); err == nil {
			t.Fatal("invalid token accepted")
		}
	}
}

func TestValidateRemoteURLRejectsInvalidSources(t *testing.T) {
	client := NewClient()
	for _, raw := range []string{
		"file:///tmp/repo",
		"ssh://example.invalid/repo",
		"https://admin@example.invalid/repo",
		"https://admin:@example.invalid/repo",
		"https://:secret@example.invalid/repo",
		"https://ad%3Amin:secret@example.invalid/repo",
		"https://admin:sec%0Aret@example.invalid/repo",
		"https://admin:sec%00ret@example.invalid/repo",
		"https://example.invalid/repo?token=secret",
		"ext::command",
	} {
		if client.ValidateRemoteURL(raw) == nil {
			t.Errorf("accepted URL %q", raw)
		}
	}
}
