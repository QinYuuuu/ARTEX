// Package taskarchive executes jobs from the durable task archive queue.
package taskarchive

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/builder/file/finding"
	archivefiles "github.com/Autumn-27/artex/builder/file/taskarchive"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	pgdb "github.com/Autumn-27/artex/db"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	trafficruntime "github.com/Autumn-27/artex/internal/runtime/traffic"
)

// Worker is owned by one application's serial archive poller.
type Worker interface {
	Recover() bool
	Wake() <-chan struct{}
	RunOne(context.Context) error
}

type worker struct {
	store    pgdb.TaskArchiveStore
	tasks    pgdb.TaskStore
	files    archivefiles.Store
	metadata pgdb.EvidenceStore
	bodies   finding.Store
	runtime  taskruntime.ArchiveLifecycle
	side     sideruntime.Runtime
	signal   taskruntime.ArchiveSignal
	traffic  trafficruntime.Recorder
	activity pgdb.ExplorationActivityStore
}

// NewWorker borrows the same task binding and notification signal as the
// management component. The scheduler calls Recover before the first claim.
func NewWorker(cfg *config.Config, dir string) (Worker, error) {
	runtime, signal, err := taskruntime.LookupArchiveWorker(cfg)
	if err != nil {
		return nil, err
	}
	source, err := trafficruntime.Lookup(cfg)
	if err != nil {
		return nil, err
	}
	side, err := sideruntime.Lookup(cfg)
	if err != nil {
		return nil, err
	}
	return &worker{
		store: pgdb.NewTaskArchiveStore(), tasks: pgdb.NewTaskStore(),
		files: archivefiles.New(dir), metadata: pgdb.NewEvidenceStore(),
		bodies:  finding.New(filepath.Join(dir, "evidence")),
		runtime: runtime, side: side, signal: signal, traffic: source.Recorder,
		activity: pgdb.NewExplorationActivityStore(),
	}, nil
}

func (w *worker) Wake() <-chan struct{} { return w.signal.Wake() }

// Recover resets interrupted jobs best-effort. All journals must be checked
// even after an error, and a failed file recovery disables polling.
func (w *worker) Recover() bool {
	if err := w.store.RecoverTaskArchiveJobs(); err != nil {
		slog.Warn("recover archive jobs", "error", err)
	}
	ready := true
	check := func(step string, err error) {
		if err != nil {
			slog.Error("recover archive files", "step", step, "error", err)
			ready = false
		}
	}
	check("staging", w.files.RecoverStages(w.store))
	check("restore", w.files.RecoverRestoreStages(w.store, w.tasks))
	check("deletes", w.files.RecoverDeletePackages(w.store))
	if !ready {
		slog.Error("archive worker disabled: startup recovery incomplete")
		return false
	}
	w.signal.NotifyWorker()
	return true
}

func (w *worker) RunOne(ctx context.Context) error {
	job, err := w.store.ClaimTaskArchiveJob(ctx)
	if err != nil || job == nil {
		return err
	}
	var runErr error
	switch job.State {
	case pgdb.Archiving:
		runErr = w.archiveTask(ctx, job)
	case pgdb.Restoring:
		runErr = w.restoreTaskArchive(ctx, job)
	case pgdb.Deleting:
		runErr = w.deleteTaskArchive(job)
	default:
		runErr = fmt.Errorf("unknown claimed archive state %q", job.State)
	}
	if runErr != nil {
		if failErr := w.store.FailTaskArchiveJob(job.ID, job.State, runErr); failErr != nil {
			return errors.Join(runErr, failErr)
		}
		return fmt.Errorf("archive job %d (%s): %w", job.ID, job.State, runErr)
	}
	// Drain another queued item without waiting for the periodic poll.
	w.signal.NotifyWorker()
	return nil
}

func (w *worker) archiveTask(ctx context.Context, job *pgdb.TaskArchive) (runErr error) {
	taskID := strconv.FormatInt(job.TaskID, 10)
	if !w.runtime.BeginArchive(taskID) {
		return errors.New("任务正在进行其他归档或删除操作")
	}
	committed := false
	defer func() {
		if !committed {
			w.runtime.AbortArchive(taskID)
		}
	}()
	drainCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err := w.runtime.DrainArchive(drainCtx, taskID)
	if err == nil {
		err = w.side.DrainTask(drainCtx, taskID)
	}
	cancel()
	if err != nil {
		return err
	}
	task, err := w.tasks.GetTask(job.TaskID)
	if err != nil {
		return err
	}
	if task == nil {
		return pgdb.ErrTaskArchiveNotFound
	}
	_ = w.store.UpdateTaskArchiveProgress(job.ID, "stage_files", 10)
	payload, fileStage, err := w.files.StageFiles(job.ID, taskID, task.ExplorationID)
	if err != nil {
		return err
	}
	defer func() {
		if !committed {
			runErr = errors.Join(runErr, fileStage.Rollback())
		}
	}()
	streamFile, err := w.files.CreateRecords(payload)
	if err != nil {
		return err
	}
	_ = w.store.UpdateTaskArchiveProgress(job.ID, "snapshot_database", 20)
	snapshot, snapshotErr := w.snapshotTaskArchive(ctx, job.TaskID, streamFile)
	var syncErr error
	if snapshotErr == nil {
		syncErr = streamFile.Sync()
	}
	closeErr := streamFile.Close()
	if err := errors.Join(snapshotErr, syncErr, closeErr); err != nil {
		return err
	}
	if snapshot.ExplorationID != task.ExplorationID {
		return errors.New("任务探索记录在归档快照期间发生变化")
	}
	if w.traffic != nil && len(snapshot.Hosts) > 0 {
		_ = w.store.UpdateTaskArchiveProgress(job.ID, "snapshot_traffic", 38)
		trafficCount, err := w.traffic.ExportHosts(snapshot.Hosts, filepath.Join(payload, "traffic"))
		if err != nil {
			return err
		}
		snapshot.DataCounts.Traffic = trafficCount
	}
	evidenceSnapshots, err := pgdb.ArchiveEvidenceSnapshots(snapshot)
	if err != nil {
		return err
	}
	if err = w.copySnapshots(ctx, evidenceSnapshots, filepath.Join(payload, "evidence")); err != nil {
		return err
	}
	_ = w.store.UpdateTaskArchiveProgress(job.ID, "compress", 50)
	pkg, err := w.files.WritePackage(job.ID, payload, snapshot)
	if err != nil {
		return err
	}
	defer func() {
		if !committed {
			_ = w.files.RemovePackage(pkg.Path)
		}
	}()
	var trafficStage trafficruntime.DeleteStage
	if w.traffic != nil && len(snapshot.ExclusiveHosts) > 0 {
		_ = w.store.UpdateTaskArchiveProgress(job.ID, "compact_traffic", 68)
		trafficStage, err = w.traffic.StageDeleteHostsExactForArchive(snapshot.ExclusiveHosts, job.ID, job.TaskID)
		if err != nil {
			return err
		}
		defer func() {
			if !committed {
				runErr = errors.Join(runErr, trafficStage.Rollback())
			}
		}()
	}
	_ = w.store.UpdateTaskArchiveProgress(job.ID, "compact_database", 78)
	if err := w.store.CompleteTaskArchive(job.ID, snapshot, pkg.Path, pkg.SHA256, pkg.OriginalSize, pkg.CompressedSize); err != nil {
		return err
	}
	committed = true
	if trafficStage != nil {
		if err := trafficStage.Commit(); err != nil {
			warning := "归档已完成，但独占流量热存储清理失败（归档包仍可恢复）：" + err.Error()
			log.Printf("[task-archive] task %s: %s", taskID, warning)
			_ = w.store.AppendTaskArchiveWarning(job.ID, warning)
		}
	}
	if err := fileStage.Commit(); err != nil {
		warning := "归档已完成，但暂存目录清理失败：" + err.Error()
		log.Printf("[task-archive] task %s: %s", taskID, warning)
		_ = w.store.AppendTaskArchiveWarning(job.ID, warning)
	}
	w.runtime.ForgetArchived(taskID, job.TaskID)
	return nil
}

func (w *worker) restoreTaskArchive(ctx context.Context, job *pgdb.TaskArchive) error {
	if err := w.files.ValidatePath(job.ArchivePath); err != nil {
		return err
	}
	// A prior attempt may have committed PostgreSQL and files, then failed only
	// while consuming the package. Finish that cleanup without replaying rows.
	if restored, err := w.store.IsTaskArchiveRestored(job.ID); err != nil {
		return err
	} else if restored {
		return w.finishRestore(job)
	}
	_ = w.store.UpdateTaskArchiveProgress(job.ID, "verify_package", 10)
	extracted, snapshot, cleanup, err := w.files.Extract(job.ID, job.ArchivePath, job.SHA256)
	if err != nil {
		return err
	}
	defer cleanup()
	if snapshot.TaskID != job.TaskID {
		return pgdb.ErrTaskArchiveFormatMismatch
	}
	if err := snapshot.ValidateFormat(); err != nil {
		return err
	}
	evidenceSnapshots, err := pgdb.ArchiveEvidenceSnapshots(snapshot)
	if err != nil {
		return err
	}
	return w.withInstalledSnapshots(ctx, evidenceSnapshots, filepath.Join(extracted, "evidence"), func() error {
		return w.restoreTaskArchivePayload(job, snapshot, extracted)
	})
}

func (w *worker) restoreTaskArchivePayload(job *pgdb.TaskArchive, snapshot *dto.TaskArchiveSnapshot, extracted string) (runErr error) {
	var err error
	var llmRecordsFile *os.File
	if snapshot.StreamedTables.LLMRecords != nil {
		llmRecordsFile, err = w.files.OpenRecords(extracted)
		if err != nil {
			return err
		}
		defer func() {
			if llmRecordsFile != nil {
				_ = llmRecordsFile.Close()
			}
		}()
	}
	if w.traffic != nil {
		_ = w.store.UpdateTaskArchiveProgress(job.ID, "restore_traffic", 35)
		if _, err := w.traffic.ImportArchive(filepath.Join(extracted, "traffic")); err != nil {
			return err
		}
	}
	_ = w.store.UpdateTaskArchiveProgress(job.ID, "restore_files", 55)
	files, err := w.files.InstallFiles(extracted, strconv.FormatInt(job.TaskID, 10), job.ID)
	if err != nil {
		return err
	}
	databaseRestored := false
	defer func() {
		if !databaseRestored {
			runErr = errors.Join(runErr, files.Rollback())
		}
	}()
	_ = w.store.UpdateTaskArchiveProgress(job.ID, "restore_database", 70)
	var warnings []string
	if llmRecordsFile != nil {
		warnings, err = w.store.RestoreTaskArchiveWithLLMRecords(
			job.ID, snapshot, job.RemainingTimeoutSeconds, llmRecordsFile,
		)
	} else {
		warnings, err = w.store.RestoreTaskArchive(job.ID, snapshot, job.RemainingTimeoutSeconds)
	}
	// A stream close error cannot undo a committed restore. Leave the
	// installed files in place for the cleanup-only retry.
	databaseRestored = err == nil
	if llmRecordsFile != nil {
		err = errors.Join(err, llmRecordsFile.Close())
		llmRecordsFile = nil
	}
	if err != nil {
		return err
	}
	for _, warning := range warnings {
		log.Printf("[task-archive] restored task %d with warning: %s", job.TaskID, warning)
	}
	if len(warnings) > 0 {
		if _, err := w.activity.AppendActivity(snapshot.ExplorationID, pgdb.Activity{
			Worker: "system", Kind: "system", Summary: "任务还原完成，但部分关联已降级", Detail: strings.Join(warnings, "\n"),
		}); err != nil {
			log.Printf("[task-archive] persist restore warnings for task %d: %v", job.TaskID, err)
		}
	}
	if err := files.Commit(); err != nil {
		return err
	}
	_ = w.store.UpdateTaskArchiveProgress(job.ID, "consume_package", 95)
	return w.finishRestore(job)
}

func (w *worker) finishRestore(job *pgdb.TaskArchive) error {
	if err := w.files.RemovePackage(job.ArchivePath); err != nil {
		return err
	}
	if err := w.store.CompleteTaskArchiveRestore(job.ID); err != nil {
		return err
	}
	w.runtime.LoadRestoredTask(job.TaskID)
	return nil
}

func (w *worker) deleteTaskArchive(job *pgdb.TaskArchive) error {
	if err := w.files.ValidatePath(job.ArchivePath); err != nil {
		return err
	}
	_ = w.store.UpdateTaskArchiveProgress(job.ID, "stage_package_delete", 35)
	staged, err := w.files.StageDelete(job.ArchivePath, job.ID)
	if err != nil {
		return err
	}
	_ = w.store.UpdateTaskArchiveProgress(job.ID, "delete_metadata", 70)
	if err := w.store.DeleteTaskArchiveStub(job.ID); err != nil {
		if staged != nil {
			_ = staged.Rollback()
		}
		return err
	}
	if staged != nil {
		if err := staged.Commit(); err != nil {
			log.Printf("[task-archive] archived task %d metadata deleted; stale package cleanup failed: %v", job.TaskID, err)
		}
	}
	return nil
}
