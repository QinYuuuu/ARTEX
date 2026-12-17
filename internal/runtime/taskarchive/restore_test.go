package taskarchive

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	mockfiles "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/file/taskarchive"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestRestoreRetriesOnlyPackageCleanupAfterCommit(t *testing.T) {
	store := mockdb.NewMockTaskArchiveStore(t)
	files := mockfiles.NewMockStore(t)
	life := mockruntime.NewMockArchiveLifecycle(t)
	signal := mockruntime.NewMockArchiveSignal(t)
	job := &db.TaskArchive{ID: 11, TaskID: 42, State: db.Restoring, ArchivePath: "archive"}
	mock.InOrder(
		store.EXPECT().ClaimTaskArchiveJob(t.Context()).Return(job, nil).Once(),
		files.EXPECT().ValidatePath(job.ArchivePath).Return(nil).Once(),
		store.EXPECT().IsTaskArchiveRestored(job.ID).Return(true, nil).Once(),
		files.EXPECT().RemovePackage(job.ArchivePath).Return(nil).Once(),
		store.EXPECT().CompleteTaskArchiveRestore(job.ID).Return(nil).Once(),
		life.EXPECT().LoadRestoredTask(job.TaskID).Once(),
		signal.EXPECT().NotifyWorker().Once(),
	)
	w := &worker{store: store, files: files, runtime: life, signal: signal}
	require.NoError(t, w.RunOne(t.Context()))
}

func TestRestorePayloadCommitBoundary(t *testing.T) {
	for _, outcome := range []string{"legacy", "streamed", "database failure", "close after commit"} {
		t.Run(outcome, func(t *testing.T) {
			store := mockdb.NewMockTaskArchiveStore(t)
			files := mockfiles.NewMockStore(t)
			life := mockruntime.NewMockArchiveLifecycle(t)
			traffic := mockruntime.NewMockTrafficRecorder(t)
			stage := mockfiles.NewMockStage(t)
			metadata := mockdb.NewMockEvidenceStore(t)
			signal := mockruntime.NewMockArchiveSignal(t)
			job := &db.TaskArchive{ID: 11, TaskID: 42, State: db.Restoring, ArchivePath: "archive", SHA256: "sum", RemainingTimeoutSeconds: 360}
			snapshot := &dto.TaskArchiveSnapshot{TaskID: 42, ExplorationID: 7, FormatVersion: 1}
			var stream *os.File
			if outcome != "legacy" {
				path := dto.TaskArchiveLLMRecordsPath
				snapshot.FormatVersion = dto.TaskArchiveFormatVersion
				snapshot.StreamedTables.LLMRecords = &path
				var err error
				stream, err = os.CreateTemp(t.TempDir(), "stream")
				require.NoError(t, err)
				files.EXPECT().OpenRecords("extracted").Return(stream, nil).Once()
			}
			locked, cleaned := false, false
			mock.InOrder(
				store.EXPECT().ClaimTaskArchiveJob(t.Context()).Return(job, nil).Once(),
				files.EXPECT().ValidatePath(job.ArchivePath).Return(nil).Once(),
				store.EXPECT().IsTaskArchiveRestored(job.ID).Return(false, nil).Once(),
				store.EXPECT().UpdateTaskArchiveProgress(job.ID, "verify_package", 10).Return(nil).Once(),
				files.EXPECT().Extract(job.ID, job.ArchivePath, job.SHA256).Return("extracted", snapshot, func() { cleaned = true }, nil).Once(),
				metadata.EXPECT().WithLock(t.Context(), mock.Anything).RunAndReturn(func(_ context.Context, fn func() error) error {
					locked = true
					defer func() { locked = false }()
					return fn()
				}).Once(),
				store.EXPECT().UpdateTaskArchiveProgress(job.ID, "restore_traffic", 35).Return(nil).Once(),
				traffic.EXPECT().ImportArchive(filepath.Join("extracted", "traffic")).Return(1, nil).Once(),
				store.EXPECT().UpdateTaskArchiveProgress(job.ID, "restore_files", 55).Return(nil).Once(),
				files.EXPECT().InstallFiles("extracted", "42", job.ID).Return(stage, nil).Once(),
				store.EXPECT().UpdateTaskArchiveProgress(job.ID, "restore_database", 70).Return(nil).Once(),
			)
			var failure error
			if outcome == "database failure" {
				failure = errors.New("restore failed")
			}
			var restore *mock.Call
			if stream == nil {
				restore = store.EXPECT().RestoreTaskArchive(job.ID, snapshot, job.RemainingTimeoutSeconds).Return(nil, nil).Once()
			} else {
				restore = store.EXPECT().RestoreTaskArchiveWithLLMRecords(job.ID, snapshot, job.RemainingTimeoutSeconds, stream).Run(func(_ int64, _ *dto.TaskArchiveSnapshot, _ int64, _ io.Reader) {
					require.True(t, locked)
					if outcome == "close after commit" {
						require.NoError(t, stream.Close())
					}
				}).Return(nil, failure).Once()
			}
			if outcome == "close after commit" {
				failure = os.ErrClosed
			}
			if failure != nil {
				if outcome == "database failure" {
					mock.InOrder(restore, stage.EXPECT().Rollback().Return(nil).Once())
				}
				store.EXPECT().FailTaskArchiveJob(job.ID, job.State, mock.Anything).Return(nil).Once()
			} else {
				mock.InOrder(restore, stage.EXPECT().Commit().Return(nil).Once(),
					store.EXPECT().UpdateTaskArchiveProgress(job.ID, "consume_package", 95).Return(nil).Once(),
					files.EXPECT().RemovePackage(job.ArchivePath).Return(nil).Once(),
					store.EXPECT().CompleteTaskArchiveRestore(job.ID).Return(nil).Once(),
					life.EXPECT().LoadRestoredTask(job.TaskID).Run(func(int64) { require.True(t, locked) }).Once(),
					signal.EXPECT().NotifyWorker().Run(func() { require.True(t, cleaned) }).Once())
			}
			w := &worker{store: store, files: files, runtime: life, signal: signal, metadata: metadata, traffic: traffic}
			require.ErrorIs(t, w.RunOne(t.Context()), failure)
			require.True(t, cleaned)
			if stream != nil {
				_, err := stream.Stat()
				require.ErrorIs(t, err, os.ErrClosed)
			}
		})
	}
}

func TestDeleteArchiveRestoresPackageOnMetadataFailure(t *testing.T) {
	store := mockdb.NewMockTaskArchiveStore(t)
	files := mockfiles.NewMockStore(t)
	stage := mockfiles.NewMockStage(t)
	job := &db.TaskArchive{ID: 11, TaskID: 42, State: db.Deleting, ArchivePath: "archive"}
	failure := errors.New("delete failed")
	markFailure := errors.New("could not mark job failed")
	mock.InOrder(
		store.EXPECT().ClaimTaskArchiveJob(t.Context()).Return(job, nil).Once(),
		files.EXPECT().ValidatePath(job.ArchivePath).Return(nil).Once(),
		store.EXPECT().UpdateTaskArchiveProgress(job.ID, "stage_package_delete", 35).Return(nil).Once(),
		files.EXPECT().StageDelete(job.ArchivePath, job.ID).Return(stage, nil).Once(),
		store.EXPECT().UpdateTaskArchiveProgress(job.ID, "delete_metadata", 70).Return(nil).Once(),
		store.EXPECT().DeleteTaskArchiveStub(job.ID).Return(failure).Once(),
		stage.EXPECT().Rollback().Return(nil).Once(),
		store.EXPECT().FailTaskArchiveJob(job.ID, job.State, failure).Return(markFailure).Once(),
	)
	w := &worker{store: store, files: files}
	err := w.RunOne(t.Context())
	require.ErrorIs(t, err, failure)
	require.ErrorIs(t, err, markFailure)
}
