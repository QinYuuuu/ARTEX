package skills

import (
	archivezip "archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/Autumn-27/artex/builder/zip"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func archive(t *testing.T, names ...string) []zip.Entry {
	t.Helper()
	var buf bytes.Buffer
	writer := archivezip.NewWriter(&buf)
	for _, name := range names {
		file, err := writer.Create(name)
		require.NoError(t, err)
		_, err = io.WriteString(file, "content")
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())
	reader, err := zip.NewReader(buf.Bytes())
	require.NoError(t, err)
	return zip.Entries(reader)
}

func TestInstallFailureKeepsExistingSkill(t *testing.T) {
	root := t.TempDir()
	store := New(&config.Config{SkillDir: root})
	require.NoError(t, store.Create("demo", []byte("original")))
	// An ordinary file/directory collision fails after extraction has started.
	_, err := store.Install("demo", "", archive(t, "SKILL.md", "docs", "docs/readme.md"), true)
	require.Error(t, err)
	content, err := store.Read(filepath.Join("demo", "SKILL.md"))
	require.NoError(t, err)
	require.Equal(t, "original", string(content))
	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, "demo", entries[0].Name())
	count, err := store.Install("demo", "", archive(t, "SKILL.md", "docs/readme.md"), true)
	require.NoError(t, err)
	require.Equal(t, 2, count)
	content, err = store.Read(filepath.Join("demo", "SKILL.md"))
	require.NoError(t, err)
	require.Equal(t, "content", string(content))
}

func TestListIncludesEmptyDirectoriesAndHidesStaging(t *testing.T) {
	root := t.TempDir()
	store := New(&config.Config{SkillDir: root})
	require.NoError(t, store.Create("demo", []byte("---\nname: demo\ndescription: text\n---\nbody")))
	require.NoError(t, store.Mkdir(filepath.Join("demo", "empty")))
	require.NoError(t, store.Mkdir(".upload-test"))
	records, err := store.List()
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Equal(t, "text", records[0].Description)
	require.Equal(t, []string{"SKILL.md", "empty/"}, records[0].Files)
}

func TestConfiguredDirectoryAndSnapshotAreIndependent(t *testing.T) {
	localRoot, snapshotRoot := t.TempDir(), t.TempDir()
	cfg := &config.Config{SkillDir: localRoot}
	local := New(cfg)
	snapshot := local.WithDirectory(snapshotRoot)
	// Mutating caller configuration or selecting a snapshot must not redirect writes.
	cfg.SkillDir = snapshotRoot
	require.NoError(t, local.Create("demo", []byte("local")))
	require.NoError(t, snapshot.Create("demo", []byte("snapshot")))
	require.NoError(t, local.Write(filepath.Join("demo", "SKILL.md"), []byte("updated local")))
	content, err := os.ReadFile(filepath.Join(localRoot, "demo", "SKILL.md"))
	require.NoError(t, err)
	require.Equal(t, "updated local", string(content))
	content, err = snapshot.Read(filepath.Join("demo", "SKILL.md"))
	require.NoError(t, err)
	require.Equal(t, "snapshot", string(content))
	require.NoError(t, local.Remove("demo"))
	require.NoError(t, snapshot.Stat("demo"))
}

func TestWriteFileCreatesParentsOnlyForValidPaths(t *testing.T) {
	root := t.TempDir()
	files := New(&config.Config{SkillDir: root})
	require.NoError(t, files.Create("demo", []byte("original")))
	require.Error(t, files.WriteFile("demo", "unexpected/../file", nil))
	require.NoDirExists(t, filepath.Join(root, "demo", "unexpected"))
	require.NoFileExists(t, filepath.Join(root, "demo", "file"))
	require.NoError(t, files.WriteFile("demo", "./docs/中文.md", []byte("one")))
	require.NoError(t, files.WriteFile("demo", "docs/中文.md", []byte("two")))
	data, err := os.ReadFile(filepath.Join(root, "demo", "docs", "中文.md"))
	require.NoError(t, err)
	require.Equal(t, "two", string(data))
	require.Error(t, files.WriteFile("demo", "SKILL.md/file", nil))
}
