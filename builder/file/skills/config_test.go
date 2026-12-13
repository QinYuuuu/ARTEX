package skills

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestReadSkillGitSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	source := NewSourceConfig(&config.Config{FilePath: path})
	c, err := source.Read()
	if err != nil || c.Enabled || c.Branch != "main" || c.IntervalSeconds != 300 {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	if err := os.WriteFile(path, []byte(`{"skill_git_source":{"enabled":true,"url":"http://localhost:8080/scanner/ARTEX-skills.git"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	c, err = source.Read()
	if err != nil || !c.Enabled || c.URL == "" || c.Branch != "main" {
		t.Fatalf("config: %+v %v", c, err)
	}
	if err := os.WriteFile(path, []byte(`{"skill_git_source":`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Read(); err == nil {
		t.Fatal("invalid JSON silently ignored")
	}
}

func TestSourceConfigCapturesPathAndReloadsOnlyDynamicSection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := &config.Config{FilePath: path}
	source := NewSourceConfig(cfg)
	other := filepath.Join(t.TempDir(), "other.json")
	cfg.FilePath = other
	t.Setenv("ARTEX_CONFIG", other)
	require.NoError(t, os.WriteFile(other, []byte(`{"skill_git_source":{"branch":"wrong"}}`), 0600))
	for _, branch := range []string{"first", "second"} {
		require.NoError(t, os.WriteFile(path, []byte(`{"database":{"dsn":123},"skill_git_source":{"branch":"`+branch+`"}}`), 0600))
		value, err := source.Read()
		require.NoError(t, err, "a dynamic read must not decode unrelated startup configuration")
		require.Equal(t, branch, value.Branch)
		require.Equal(t, 300, value.IntervalSeconds)
	}
	require.NoError(t, os.WriteFile(path, []byte(`{"skill_git_source":false}`), 0600))
	_, err := source.Read()
	require.ErrorContains(t, err, "parse skill_git_source")
}
