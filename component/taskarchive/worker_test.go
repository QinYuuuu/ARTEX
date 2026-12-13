package taskarchive

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type archiveLifecycle struct {
	barrier, drained bool
}

func (l *archiveLifecycle) BeginArchive(string) bool                   { l.barrier = true; return true }
func (l *archiveLifecycle) AbortArchive(string)                        { l.barrier = false }
func (l *archiveLifecycle) DrainArchive(context.Context, string) error { l.drained = true; return nil }
func (*archiveLifecycle) ForgetArchived(string, int64)                 { panic("unexpected commit") }
func (*archiveLifecycle) LoadRestoredTask(int64)                       { panic("unexpected restore") }

func TestArchiveDrainsBeforeSnapshotAndRollsBackFilesOnFailure(t *testing.T) {
	tasks := mockdb.NewMockTaskStore(t)
	archives := mockdb.NewMockTaskArchiveStore(t)
	snapshots := mockcomponent.NewMockTaskArchive(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "tasks", "42", "fixture")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0755))
	require.NoError(t, os.WriteFile(file, []byte("original"), 0600))
	life := &archiveLifecycle{}
	w := &worker{dir: dir, tasks: tasks, store: archives, snapshots: snapshots, runtime: life}
	tasks.EXPECT().GetTask(int64(42)).Return(&db.Task{ID: 42, ExplorationID: 7}, nil).Once()
	archives.EXPECT().UpdateTaskArchiveProgress(int64(11), "stage_files", 10).Return(nil).Once()
	archives.EXPECT().UpdateTaskArchiveProgress(int64(11), "snapshot_database", 20).Return(nil).Once()
	failure := errors.New("snapshot failed")
	snapshots.EXPECT().SnapshotTaskArchiveWithLLMRecords(int64(42), mock.Anything).RunAndReturn(func(_ int64, _ io.Writer) (*dto.TaskArchiveSnapshot, error) {
		if !life.drained {
			t.Error("snapshot started before drain completed")
		}
		if !life.barrier {
			t.Error("snapshot started without admission barrier")
		}
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Error("workspace was not staged before database snapshot")
		}
		return nil, failure
	}).Once()
	err := w.archiveTask(t.Context(), &db.TaskArchive{ID: 11, TaskID: 42})
	require.ErrorIs(t, err, failure)
	require.False(t, life.barrier)
	contents, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Equal(t, "original", string(contents))
}
