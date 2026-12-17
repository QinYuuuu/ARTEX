package taskarchive

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/require"
)

func TestTaskArchivePackageFilesRoundTrip(t *testing.T) {
	dataDir := t.TempDir()
	taskID := "42"
	explorationID := int64(73)
	taskFile := filepath.Join(dataDir, "tasks", taskID, "uploads", "evidence.txt")
	transcriptFile := filepath.Join(dataDir, "transcripts", "exp73-worker-1.jsonl")
	unrelatedTranscript := filepath.Join(dataDir, "transcripts", "exp74-worker-1.jsonl")
	for path, body := range map[string]string{
		taskFile:            "task evidence",
		transcriptFile:      "transcript",
		unrelatedTranscript: "leave me hot",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	files := New(dataDir)
	payload, stage, err := files.StageFiles(1, taskID, explorationID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(taskFile); !os.IsNotExist(err) {
		t.Fatalf("task file still hot after staging: %v", err)
	}
	if _, err := os.Stat(transcriptFile); !os.IsNotExist(err) {
		t.Fatalf("task transcript still hot after staging: %v", err)
	}
	if _, err := os.Stat(unrelatedTranscript); err != nil {
		t.Fatalf("unrelated transcript was staged: %v", err)
	}

	stream, err := files.CreateRecords(payload)
	require.NoError(t, err)
	streamBody := []byte("{\"id\":1,\"raw_request\":\"large\"}\n")
	_, err = stream.Write(streamBody)
	require.NoError(t, err)
	require.NoError(t, stream.Close())
	_, err = files.CreateRecords(payload)
	require.ErrorIs(t, err, os.ErrExist)
	llmRecordsPath := dto.TaskArchiveLLMRecordsPath
	snapshot := &dto.TaskArchiveSnapshot{
		FormatVersion: dto.TaskArchiveFormatVersion, TaskID: 42, ExplorationID: explorationID,
		StreamedTables: dto.TaskArchiveStreamedTables{LLMRecords: &llmRecordsPath},
	}
	pkg, err := files.WritePackage(1, payload, snapshot)
	require.NoError(t, err)
	require.Equal(t, Path(dataDir, 1, taskID), pkg.Path)
	require.Positive(t, pkg.OriginalSize)
	require.Positive(t, pkg.CompressedSize)
	require.NotEmpty(t, pkg.SHA256)
	require.NoError(t, stage.Commit())

	_, _, _, err = files.Extract(1, pkg.Path, "deadbeef")
	require.Error(t, err)
	entries, err := os.ReadDir(filepath.Join(Root(dataDir), ".restore"))
	require.NoError(t, err)
	require.Empty(t, entries)

	extracted, manifest, cleanup, err := files.Extract(1, pkg.Path, pkg.SHA256)
	require.NoError(t, err)
	defer cleanup()
	require.Equal(t, snapshot.TaskID, manifest.TaskID)
	require.Equal(t, snapshot.StreamedTables, manifest.StreamedTables)
	records, err := files.OpenRecords(extracted)
	require.NoError(t, err)
	got, err := io.ReadAll(records)
	require.NoError(t, records.Close())
	require.NoError(t, err)
	require.Equal(t, streamBody, got)
	installed, err := files.InstallFiles(extracted, taskID, 1)
	require.NoError(t, err)
	require.NoError(t, installed.Commit())
	for path, want := range map[string]string{taskFile: "task evidence", transcriptFile: "transcript"} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("restored %s = %q, %v; want %q", path, got, err, want)
		}
	}
}

func TestArchiveStoreDelete(t *testing.T) {
	dir := t.TempDir()
	files := New(dir)
	path := Path(dir, 11, "42")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), archiveDirMode))
	require.NoError(t, os.WriteFile(path, []byte("package"), archiveFileMode))

	staged, err := files.StageDelete(path, 11)
	require.NoError(t, err)
	require.NoFileExists(t, path)
	require.NoError(t, staged.Rollback())
	require.FileExists(t, path)
	staged, err = files.StageDelete(path, 11)
	require.NoError(t, err)
	require.NoError(t, staged.Commit())
	staged, err = files.StageDelete(path, 11)
	require.NoError(t, err)
	require.Nil(t, staged)
	require.NoError(t, files.RemovePackage(path))

	outside := filepath.Join(dir, "unrelated")
	require.NoError(t, os.WriteFile(outside, nil, archiveFileMode))
	_, err = files.StageDelete(outside, 11)
	require.Error(t, err)
	require.Error(t, files.RemovePackage(outside))
	require.FileExists(t, outside)
}

func TestTaskArchivePackageSkipsSymlink(t *testing.T) {
	dataDir := t.TempDir()
	payload := filepath.Join(dataDir, "payload")
	if err := os.MkdirAll(payload, archiveDirMode); err != nil {
		t.Fatal(err)
	}
	regular := filepath.Join(payload, "keep.txt")
	if err := os.WriteFile(regular, []byte("keep me"), archiveFileMode); err != nil {
		t.Fatal(err)
	}
	// 工作目录里出现的符号链接应被跳过，而不是让整个归档失败。
	if err := os.Symlink(regular, filepath.Join(payload, "link.txt")); err != nil {
		t.Skipf("symlink unsupported on this platform: %v", err)
	}

	archivePath := filepath.Join(dataDir, "archive.tar.zst")
	snapshot := &dto.TaskArchiveSnapshot{FormatVersion: dto.TaskArchiveFormatVersion, TaskID: 42}
	_, _, checksum, err := WritePackage(archivePath, payload, snapshot)
	if err != nil {
		t.Fatalf("archive should skip symlink, not fail: %v", err)
	}
	extracted := filepath.Join(dataDir, "restore")
	if err := ExtractPackage(archivePath, checksum, extracted); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(extracted, "keep.txt")); err != nil || string(got) != "keep me" {
		t.Fatalf("regular file not archived: got=%q err=%v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(extracted, "link.txt")); !os.IsNotExist(err) {
		t.Fatalf("symlink should have been skipped, but link.txt exists: %v", err)
	}
}

func TestTaskArchiveStageJournalRollsBackInterruptedMoves(t *testing.T) {
	dataDir := t.TempDir()
	taskFile := filepath.Join(dataDir, "tasks", "42", "evidence.txt")
	transcriptFile := filepath.Join(dataDir, "transcripts", "exp73-worker.jsonl")
	for _, path := range []string{taskFile, transcriptFile} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(path), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	stage, err := StageFiles(dataDir, 9, "42", 73)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(stage.root, "journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	var journal archiveStageJournal
	if err := json.Unmarshal(raw, &journal); err != nil {
		t.Fatal(err)
	}
	if len(journal.Moves) != 2 {
		t.Fatalf("journal moves=%d, want 2", len(journal.Moves))
	}
	recovered := &FileStage{root: stage.root, payload: stage.payload, journal: journal}
	if err := recovered.Rollback(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{taskFile, transcriptFile} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("interrupted archive did not restore %s: %v", path, err)
		}
	}
}

func TestTaskArchiveRestoreJournalRollsBackInterruptedInstall(t *testing.T) {
	dataDir := t.TempDir()
	extracted := filepath.Join(dataDir, "archives", "tasks", ".restore", "11-test")
	source := filepath.Join(extracted, "files", "tasks", "42", "evidence.txt")
	if err := os.MkdirAll(filepath.Dir(source), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("evidence"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := InstallFiles(dataDir, extracted, "42", 11)
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(dataDir, "tasks", "42", "evidence.txt")
	if _, err := os.Stat(destination); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(extracted, "restore-journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	var journal archiveRestoreJournal
	if err := json.Unmarshal(raw, &journal); err != nil {
		t.Fatal(err)
	}
	if journal.ArchiveID != 11 || len(journal.Moves) != 1 {
		t.Fatalf("unexpected restore journal: %+v", journal)
	}
	recovered := &RestoreFiles{extracted: extracted, moves: journal.Moves}
	if err := recovered.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatalf("hot destination remains after restore rollback: %v", err)
	}
	if got, err := os.ReadFile(source); err != nil || string(got) != "evidence" {
		t.Fatalf("restore source=%q err=%v", got, err)
	}
}

func TestTaskArchiveDeletePackageCanResumeFromStagedPath(t *testing.T) {
	dataDir := t.TempDir()
	archivePath := Path(dataDir, 21, "42")
	if err := os.MkdirAll(filepath.Dir(archivePath), archiveDirMode); err != nil {
		t.Fatal(err)
	}
	staged := archivePath + ".deleting-21"
	if err := os.WriteFile(staged, []byte("archive"), archiveFileMode); err != nil {
		t.Fatal(err)
	}
	got, moved, err := StagePackageDelete(archivePath, 21)
	if err != nil || !moved || got != staged {
		t.Fatalf("resume staged package path=%q moved=%v err=%v", got, moved, err)
	}
}

func TestTaskArchivePackageRejectsTraversal(t *testing.T) {
	var compressed bytes.Buffer
	encoder, err := zstd.NewWriter(&compressed)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(encoder)
	content := []byte("escape")
	if err := tw.WriteHeader(&tar.Header{Name: "../escape.txt", Mode: 0o600, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := encoder.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "malicious.tar.zst")
	if err := os.WriteFile(path, compressed.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := ExtractPackage(path, "", root); err == nil {
		t.Fatal("path traversal archive was accepted")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "escape.txt")); !os.IsNotExist(err) {
		t.Fatalf("traversal wrote outside destination: %v", err)
	}
}
