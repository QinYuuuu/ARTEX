package traffic

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExactDeletionJournalsHostsWithoutTrees(t *testing.T) {
	dir := t.TempDir()
	meta := Recovery{ArchiveID: 17, TaskID: 42, Hosts: []string{"example"}}
	_, err := New(dir).StageHosts(meta.Hosts, &meta)
	require.NoError(t, err)
	journals, err := filepath.Glob(filepath.Join(dir, "_delete_staging", "*", "journal.json"))
	require.NoError(t, err)
	require.Len(t, journals, 1)
	raw, err := os.ReadFile(journals[0])
	require.NoError(t, err)
	require.JSONEq(t, `{"version":1,"archive_id":17,"task_id":42,"hosts":["example"],"moves":null}`, string(raw))
	pending, err := New(dir).PendingStages()
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.Equal(t, meta, pending[0].Recovery)
	require.NoError(t, pending[0].Stage.Commit())
	require.NoFileExists(t, journals[0])
}

func TestRecoveryContinuesPastInvalidJournals(t *testing.T) {
	dir := t.TempDir()
	parent := filepath.Join(dir, "_delete_staging")
	source := filepath.Join(dir, "host")
	staged := filepath.Join(parent, "valid", "0-host")
	require.NoError(t, os.MkdirAll(staged, 0o700))
	for name, raw := range map[string]string{
		"missing":     "",
		"invalid":     "{",
		"unsupported": `{"version":2}`,
		"escape":      fmt.Sprintf(`{"version":1,"moves":[{"source":%q,"staged":%q}]}`, filepath.Join(t.TempDir(), "other"), staged),
		"wrong-stage": fmt.Sprintf(`{"version":1,"moves":[{"source":%q,"staged":%q}]}`, source, staged),
		"valid":       fmt.Sprintf(`{"version":1,"moves":[{"source":%q,"staged":%q}]}`, source, staged),
	} {
		stage := filepath.Join(parent, name)
		require.NoError(t, os.MkdirAll(stage, 0o700))
		if raw != "" {
			require.NoError(t, os.WriteFile(filepath.Join(stage, "journal.json"), []byte(raw), 0o600))
		}
	}
	pending, err := New(dir).PendingStages()
	require.ErrorContains(t, err, "越界路径")
	require.ErrorContains(t, err, "版本")
	require.ErrorContains(t, err, "读取流量暂存日志")
	require.Len(t, pending, 1)
	require.NoError(t, pending[0].Stage.Rollback())
	require.DirExists(t, source)
	require.DirExists(t, filepath.Join(parent, "missing"))
	require.DirExists(t, filepath.Join(parent, "escape"))
}
