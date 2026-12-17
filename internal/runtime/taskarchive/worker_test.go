package taskarchive

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	mockfinding "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/file/finding"
	mockfiles "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/file/taskarchive"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	archivefiles "github.com/Autumn-27/artex/builder/file/taskarchive"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestArchiveDrainsBeforeSnapshotAndRollsBackFilesOnFailure(t *testing.T) {
	tasks := mockdb.NewMockTaskStore(t)
	store := mockdb.NewMockTaskArchiveStore(t)
	files := mockfiles.NewMockStore(t)
	stage := mockfiles.NewMockStage(t)
	life := mockruntime.NewMockArchiveLifecycle(t)
	side := mockruntime.NewMockSideRuntime(t)
	w := &worker{side: side, tasks: tasks, store: store, files: files, runtime: life}
	job := &db.TaskArchive{ID: 11, TaskID: 42, State: db.Archiving}
	stream, err := os.CreateTemp(t.TempDir(), "records")
	require.NoError(t, err)
	failure := errors.New("snapshot failed")
	var drain context.Context
	mock.InOrder(
		store.EXPECT().ClaimTaskArchiveJob(t.Context()).Return(job, nil).Once(),
		life.EXPECT().BeginArchive("42").Return(true).Once(),
		life.EXPECT().DrainArchive(mock.Anything, "42").Run(func(ctx context.Context, _ string) { drain = ctx }).Return(nil).Once(),
		side.EXPECT().DrainTask(mock.Anything, "42").Run(func(ctx context.Context, _ string) {
			require.Same(t, drain, ctx)
			deadline, ok := ctx.Deadline()
			require.True(t, ok)
			require.InDelta(t, 10, time.Until(deadline).Seconds(), 0.5)
		}).Return(nil).Once(),
		tasks.EXPECT().GetTask(job.TaskID).Return(&db.Task{ID: 42, ExplorationID: 7}, nil).Once(),
		store.EXPECT().UpdateTaskArchiveProgress(job.ID, "stage_files", 10).Return(nil).Once(),
		files.EXPECT().StageFiles(job.ID, "42", int64(7)).Return("payload", stage, nil).Once(),
		files.EXPECT().CreateRecords("payload").Return(stream, nil).Once(),
		store.EXPECT().UpdateTaskArchiveProgress(job.ID, "snapshot_database", 20).Return(nil).Once(),
		store.EXPECT().ReadTaskArchive(mock.Anything, job.TaskID, mock.Anything).Run(func(_ context.Context, _ int64, out chan<- dto.TaskArchiveLLMRecord) { close(out) }).Return(nil, failure).Once(),
		stage.EXPECT().Rollback().Run(func() {
			_, err := stream.Stat()
			require.ErrorIs(t, err, os.ErrClosed)
		}).Return(nil).Once(),
		life.EXPECT().AbortArchive("42").Once(),
		store.EXPECT().FailTaskArchiveJob(job.ID, job.State, mock.Anything).Return(nil).Once(),
	)
	require.ErrorIs(t, w.RunOne(t.Context()), failure)
}

func TestArchiveAbortsBarrierWhenSideDrainFails(t *testing.T) {
	life := mockruntime.NewMockArchiveLifecycle(t)
	side := mockruntime.NewMockSideRuntime(t)
	mock.InOrder(
		life.EXPECT().BeginArchive("42").Return(true).Once(),
		life.EXPECT().DrainArchive(mock.Anything, "42").Return(nil).Once(),
		side.EXPECT().DrainTask(mock.Anything, "42").Return(context.DeadlineExceeded).Once(),
		life.EXPECT().AbortArchive("42").Once(),
	)
	w := &worker{runtime: life, side: side, tasks: mockdb.NewMockTaskStore(t)}
	err := w.archiveTask(t.Context(), &db.TaskArchive{ID: 11, TaskID: 42})
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestArchiveCommitOrdersCleanupAndPublication(t *testing.T) {
	for _, failed := range []bool{true, false} {
		t.Run(map[bool]string{true: "rollback", false: "cleanup warnings"}[failed], func(t *testing.T) {
			store := mockdb.NewMockTaskArchiveStore(t)
			tasks := mockdb.NewMockTaskStore(t)
			life := mockruntime.NewMockArchiveLifecycle(t)
			side := mockruntime.NewMockSideRuntime(t)
			files := mockfiles.NewMockStore(t)
			stage := mockfiles.NewMockStage(t)
			traffic := mockruntime.NewMockTrafficRecorder(t)
			deletion := mockruntime.NewMockTrafficDeleteStage(t)
			signal := mockruntime.NewMockArchiveSignal(t)
			metadata := mockdb.NewMockEvidenceStore(t)
			locked := false
			bodies := mockfinding.NewMockStore(t)
			bodies.EXPECT().CopySnapshots(mock.Anything, filepath.Join("payload", "evidence")).Run(func([]db.TrafficEvidenceSnapshot, string) {
				require.True(t, locked)
			}).Return(nil).Once()
			w := &worker{store: store, tasks: tasks, runtime: life, side: side, files: files, traffic: traffic, signal: signal, metadata: metadata, bodies: bodies}
			job := &db.TaskArchive{ID: 11, TaskID: 42, State: db.Archiving}
			host := "example.org"
			data := &db.TaskArchiveData{TaskID: 42, ExplorationID: 7, ExclusiveHosts: []string{host}}
			data.Tables.Assets = []dto.TaskArchiveAsset{{Domain: &host}}
			stream, err := os.CreateTemp(t.TempDir(), "records")
			require.NoError(t, err)
			pkg := archivefiles.Package{Path: "archive", SHA256: "sum", OriginalSize: 80, CompressedSize: 40}
			var commitErr error
			if failed {
				commitErr = errors.New("compaction failed")
			}
			commit := store.EXPECT().CompleteTaskArchive(job.ID, mock.Anything, pkg.Path, pkg.SHA256, pkg.OriginalSize, pkg.CompressedSize).Return(commitErr).Once()
			mock.InOrder(
				store.EXPECT().ClaimTaskArchiveJob(t.Context()).Return(job, nil).Once(),
				life.EXPECT().BeginArchive("42").Return(true).Once(),
				life.EXPECT().DrainArchive(mock.Anything, "42").Return(nil).Once(),
				side.EXPECT().DrainTask(mock.Anything, "42").Return(nil).Once(),
				tasks.EXPECT().GetTask(job.TaskID).Return(&db.Task{ID: 42, ExplorationID: 7}, nil).Once(),
				store.EXPECT().UpdateTaskArchiveProgress(job.ID, "stage_files", 10).Return(nil).Once(),
				files.EXPECT().StageFiles(job.ID, "42", int64(7)).Return("payload", stage, nil).Once(),
				files.EXPECT().CreateRecords("payload").Return(stream, nil).Once(),
				store.EXPECT().UpdateTaskArchiveProgress(job.ID, "snapshot_database", 20).Return(nil).Once(),
				store.EXPECT().ReadTaskArchive(mock.Anything, job.TaskID, mock.Anything).Run(func(_ context.Context, _ int64, rows chan<- dto.TaskArchiveLLMRecord) { close(rows) }).Return(data, nil).Once(),
				store.EXPECT().UpdateTaskArchiveProgress(job.ID, "snapshot_traffic", 38).Return(nil).Once(),
				traffic.EXPECT().ExportHosts([]string{host}, filepath.Join("payload", "traffic")).Return(3, nil).Once(),
				metadata.EXPECT().WithLock(t.Context(), mock.Anything).RunAndReturn(func(_ context.Context, fn func() error) error {
					locked = true
					defer func() { locked = false }()
					return fn()
				}).Once(),
				store.EXPECT().UpdateTaskArchiveProgress(job.ID, "compress", 50).Return(nil).Once(),
				files.EXPECT().WritePackage(job.ID, "payload", mock.MatchedBy(func(snapshot *dto.TaskArchiveSnapshot) bool { return snapshot.DataCounts.Traffic == 3 })).Return(pkg, nil).Once(),
				store.EXPECT().UpdateTaskArchiveProgress(job.ID, "compact_traffic", 68).Return(nil).Once(),
				traffic.EXPECT().StageDeleteHostsExactForArchive([]string{host}, job.ID, job.TaskID).Return(deletion, nil).Once(),
				store.EXPECT().UpdateTaskArchiveProgress(job.ID, "compact_database", 78).Return(nil).Once(),
				commit,
			)
			if failed {
				mock.InOrder(commit, deletion.EXPECT().Rollback().Return(nil).Once(),
					files.EXPECT().RemovePackage(pkg.Path).Return(nil).Once(), stage.EXPECT().Rollback().Return(nil).Once(),
					life.EXPECT().AbortArchive("42").Once(), store.EXPECT().FailTaskArchiveJob(job.ID, job.State, mock.Anything).Return(nil).Once())
			} else {
				mock.InOrder(commit, deletion.EXPECT().Commit().Return(errors.New("traffic")).Once(),
					store.EXPECT().AppendTaskArchiveWarning(job.ID, mock.Anything).Return(nil).Once(),
					stage.EXPECT().Commit().Return(errors.New("files")).Once(),
					store.EXPECT().AppendTaskArchiveWarning(job.ID, mock.Anything).Return(nil).Once(),
					life.EXPECT().ForgetArchived("42", job.TaskID).Once(), signal.EXPECT().NotifyWorker().Once())
			}
			require.ErrorIs(t, w.RunOne(t.Context()), commitErr)
		})
	}
}
