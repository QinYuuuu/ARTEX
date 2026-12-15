package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPostgresDSNPrecedence(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	os.WriteFile(cfgPath, []byte(`{"database":{"host":"10.1.2.3","port":6000,"user":"u","password":"p","dbname":"d","sslmode":"require"}}`), 0o644)
	t.Setenv("ARTEX_CONFIG", cfgPath)

	// no env DSN → built from config file fields
	t.Setenv("ARTEX_PG_DSN", "")
	cfg, err := LoadConfig(Options{})
	got := cfg.Database.DSN
	want := "postgres://u:p@10.1.2.3:6000/d?sslmode=require"
	if err != nil || got != want {
		t.Fatalf("from file: got %q err %v want %q", got, err, want)
	}

	// env wins over config file
	t.Setenv("ARTEX_PG_DSN", "postgres://envwins/x")
	if cfg, err := LoadConfig(Options{}); err != nil || cfg.Database.DSN != "postgres://envwins/x" {
		t.Fatalf("env should win, got %q err %v", cfg.Database.DSN, err)
	}

	// no env, no file → error (no built-in default)
	t.Setenv("ARTEX_PG_DSN", "")
	t.Setenv("ARTEX_CONFIG", filepath.Join(dir, "nope.json"))
	if cfg, err := LoadConfig(Options{}); err == nil {
		t.Fatalf("missing config should error, got %q", cfg.Database.DSN)
	}

	// full dsn in config file is used verbatim
	os.WriteFile(cfgPath, []byte(`{"database":{"dsn":"postgres://full/dsn"}}`), 0o644)
	t.Setenv("ARTEX_CONFIG", cfgPath)
	if cfg, err := LoadConfig(Options{}); err != nil || cfg.Database.DSN != "postgres://full/dsn" {
		t.Fatalf("file dsn verbatim, got %q err %v", cfg.Database.DSN, err)
	}
}

func TestLoadConfigResolvesPathsAndDoesNotCreateResources(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	t.Setenv("ARTEX_CONFIG", "config.json")
	t.Setenv("ARTEX_PG_DSN", "")
	t.Setenv("ARTEX_SKILL_DIR", "")
	require.NoError(t, os.WriteFile("config.json", []byte(`{"database":{"dbname":"test","user":"u","password":"p@ss"},"skill_dir":" file-skills "}`), 0600))
	cfg, err := LoadConfig(Options{})
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, "config.json"), cfg.FilePath)
	require.Equal(t, filepath.Join(root, "file-skills"), cfg.SkillDir)
	require.Equal(t, filepath.Join(cfg.BaseDir, "data"), cfg.DataDir)
	require.Equal(t, filepath.Join(cfg.DataDir, "traffic", "_index", "index.sqlite"), cfg.SQLite.Path)
	require.Equal(t, ":8787", cfg.ListenAddr)
	require.Equal(t, "127.0.0.1:8788", cfg.ProxyAddr)
	require.Equal(t, "postgres://u:p%40ss@127.0.0.1:5432/test?sslmode=disable", cfg.Database.DSN)
	require.NoDirExists(t, cfg.SkillDir)
	require.NoDirExists(t, cfg.DataDir)

	t.Setenv("ARTEX_SKILL_DIR", " env-skills ")
	t.Setenv("ARTEX_PG_DSN", " postgres://env.invalid/test ")
	data, addr, proxy := "work", "127.0.0.1:9999", ""
	overridden, err := LoadConfig(Options{DataDir: &data, ListenAddr: &addr, ProxyAddr: &proxy})
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, "work"), overridden.DataDir)
	require.Equal(t, filepath.Join(root, "work", "traffic", "_index", "index.sqlite"), overridden.SQLite.Path)
	require.NoDirExists(t, overridden.DataDir)
	require.Equal(t, filepath.Join(root, "env-skills"), overridden.SkillDir)
	require.Equal(t, addr, overridden.ListenAddr)
	require.Empty(t, overridden.ProxyAddr, "an explicit empty proxy must disable the listener")
	require.Equal(t, "postgres://env.invalid/test", overridden.Database.DSN)
	require.Equal(t, "环境变量 ARTEX_PG_DSN", overridden.DatabaseSource)
	data, addr, proxy = "changed", "changed", "changed"
	require.Equal(t, "127.0.0.1:9999", overridden.ListenAddr, "the snapshot must not retain option pointers")
	require.Equal(t, filepath.Join(root, "file-skills"), cfg.SkillDir, "later loads must not mutate earlier snapshots")

	empty := ""
	explicitEmpty, err := LoadConfig(Options{DataDir: &empty})
	require.NoError(t, err)
	require.Equal(t, root, explicitEmpty.DataDir)
	require.Equal(t, filepath.Join(root, "traffic", "_index", "index.sqlite"), explicitEmpty.SQLite.Path)
}

func TestConfigPathPrecedence(t *testing.T) {
	cwd, executableDir := t.TempDir(), t.TempDir()
	t.Chdir(cwd)
	t.Setenv("ARTEX_CONFIG", "")
	path, err := configPath(executableDir)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(cwd, "config.json"), path)
	require.NoError(t, os.WriteFile(filepath.Join(executableDir, "config.json"), []byte(`{}`), 0600))
	path, err = configPath(executableDir)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(executableDir, "config.json"), path)
	require.NoError(t, os.WriteFile("config.json", []byte(`{}`), 0600))
	path, err = configPath(executableDir)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(cwd, "config.json"), path)
	t.Setenv("ARTEX_CONFIG", " explicit.json ")
	path, err = configPath(executableDir)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(cwd, "explicit.json"), path)
}

func TestLoadConfigPreservesEnvironmentFallback(t *testing.T) {
	t.Setenv("ARTEX_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ARTEX_PG_DSN", "postgres://env.invalid/test")
	t.Setenv("ARTEX_SKILL_DIR", "")
	missing, err := LoadConfig(Options{})
	require.NoError(t, err)
	require.Equal(t, filepath.Join(missing.BaseDir, "skills"), missing.SkillDir)
	require.NoError(t, os.WriteFile(missing.FilePath, []byte(`{broken`), 0600))
	fallback, err := LoadConfig(Options{})
	require.NoError(t, err, "legacy startup allows environment configuration despite a malformed file")
	require.Equal(t, missing, fallback)
}

func TestSideRequestOutputTokenEnvironment(t *testing.T) {
	t.Setenv("ARTEX_PG_DSN", "postgres://test.invalid/test")
	t.Setenv("ARTEX_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
	for _, tc := range []struct {
		value string
		want  int
	}{
		{"", 0}, {"bad", 0}, {"255", 0}, {"256", 256}, {"1024", 1024}, {"32768", 32768}, {"32769", 0},
	} {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv("ARTEX_BTW_MAX_OUTPUT_TOKENS", tc.value)
			if cfg, err := LoadConfig(Options{}); err != nil || cfg.SideRequestOutputTokens != tc.want {
				t.Fatalf("output tokens = %d, want %d; error: %v", cfg.SideRequestOutputTokens, tc.want, err)
			}
		})
	}
}
