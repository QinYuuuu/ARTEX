package tasks

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	taskfiles "github.com/Autumn-27/artex/builder/file/task"
)

func TestRollbackTaskDeletePreservesCauseAndRestoreFailure(t *testing.T) {
	dataDir := t.TempDir()
	workspace := filepath.Join(dataDir, "tasks", "77")
	if err := os.MkdirAll(filepath.Join(workspace, "subagents"), 0755); err != nil {
		t.Fatal(err)
	}

	stage, err := taskfiles.StageDelete(dataDir, "77", 12)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(workspace, []byte("conflict"), 0o644); err != nil {
		t.Fatal(err)
	}
	cause := errors.New("forced PostgreSQL delete failure")
	err = rollbackTaskDelete(cause, nil, stage)
	if err == nil || !errors.Is(err, cause) || !strings.Contains(err.Error(), "destination already exists") {
		t.Fatalf("rollback err=%v, want original and restore errors", err)
	}
	staged, globErr := filepath.Glob(filepath.Join(dataDir, ".delete-staging", "task-77-*", "0-77"))
	if globErr != nil || len(staged) != 1 {
		t.Fatalf("staged workspace was lost after failed restore: paths=%v err=%v", staged, globErr)
	}
}
