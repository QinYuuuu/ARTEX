package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadSkillGitSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ARTEX_CONFIG", path)
	c, err := ReadSkillGitSource()
	if err != nil || c.Enabled || c.Branch != "main" || c.IntervalSeconds != 300 {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	if err := os.WriteFile(path, []byte(`{"skill_git_source":{"enabled":true,"url":"http://localhost:8080/scanner/ARTEX-skills.git"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	c, err = ReadSkillGitSource()
	if err != nil || !c.Enabled || c.URL == "" || c.Branch != "main" {
		t.Fatalf("config: %+v %v", c, err)
	}
	if err := os.WriteFile(path, []byte(`{"skill_git_source":`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSkillGitSource(); err == nil {
		t.Fatal("invalid JSON silently ignored")
	}
}

func TestPostgresDSNPrecedence(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	os.WriteFile(cfgPath, []byte(`{"database":{"host":"10.1.2.3","port":6000,"user":"u","password":"p","dbname":"d","sslmode":"require"}}`), 0o644)
	t.Setenv("ARTEX_CONFIG", cfgPath)

	// no env DSN → built from config file fields
	t.Setenv("ARTEX_PG_DSN", "")
	got, _, err := PostgresDSN()
	want := "postgres://u:p@10.1.2.3:6000/d?sslmode=require"
	if err != nil || got != want {
		t.Fatalf("from file: got %q err %v want %q", got, err, want)
	}

	// env wins over config file
	t.Setenv("ARTEX_PG_DSN", "postgres://envwins/x")
	if got, _, err := PostgresDSN(); err != nil || got != "postgres://envwins/x" {
		t.Fatalf("env should win, got %q err %v", got, err)
	}

	// no env, no file → error (no built-in default)
	t.Setenv("ARTEX_PG_DSN", "")
	t.Setenv("ARTEX_CONFIG", filepath.Join(dir, "nope.json"))
	if got, _, err := PostgresDSN(); err == nil {
		t.Fatalf("missing config should error, got %q", got)
	}

	// full dsn in config file is used verbatim
	os.WriteFile(cfgPath, []byte(`{"database":{"dsn":"postgres://full/dsn"}}`), 0o644)
	t.Setenv("ARTEX_CONFIG", cfgPath)
	if got, _, err := PostgresDSN(); err != nil || got != "postgres://full/dsn" {
		t.Fatalf("file dsn verbatim, got %q err %v", got, err)
	}
}

func TestSideRequestOutputTokenEnvironment(t *testing.T) {
	t.Setenv("ARTEX_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
	for _, tc := range []struct {
		value string
		want  int
	}{
		{"", 0}, {"bad", 0}, {"255", 0}, {"256", 256}, {"1024", 1024}, {"32768", 32768}, {"32769", 0},
	} {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv("ARTEX_BTW_MAX_OUTPUT_TOKENS", tc.value)
			if got := Load().SideRequestOutputTokens; got != tc.want {
				t.Fatalf("output tokens = %d, want %d", got, tc.want)
			}
		})
	}
}
