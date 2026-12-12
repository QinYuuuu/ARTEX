package taskarchive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	archivefiles "github.com/Autumn-27/artex/builder/file/taskarchive"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/exploration"
	"github.com/Autumn-27/artex/config"
	pgdb "github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/taskarchive"
	legacytraffic "github.com/Autumn-27/artex/internal/compat/traffic"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/artex/traffic"
)

type worker struct {
	dir          string
	store        pgdb.TaskArchiveStore
	tasks        pgdb.TaskStore
	snapshots    component.TaskArchive
	evidence     component.FindingEvidence
	runtime      legacy.WorkerRuntime
	notifyWorker func()
	traffic      *traffic.Traffic
	explorations func(int64) pgdb.ExplorationStore
}

// NewWorker constructs a stateless archive processor; the lifecycle owner
// explicitly recovers and schedules it, using the application context.
func NewWorker(cfg *config.Config, dir string) (component.TaskArchiveWorker, error) {
	runtime, err := legacy.GetWorker(cfg)
	if err != nil {
		return nil, err
	}
	_, signal, err := taskruntime.LookupArchives(cfg)
	if err != nil {
		return nil, err
	}
	source, err := legacytraffic.Get(cfg)
	if err != nil {
		return nil, err
	}
	evidence, err := exploration.NewFindingEvidence(cfg, dir)
	if err != nil {
		return nil, err
	}
	return &worker{
		dir: dir, store: pgdb.NewTaskArchiveStore(), tasks: pgdb.NewTaskStore(),
		snapshots: New(), evidence: evidence, runtime: runtime, notifyWorker: signal.NotifyWorker,
		traffic: source.Source(), explorations: pgdb.NewExplorationStore,
	}, nil
}
func (w *worker) Recover() bool {
	return recoverTaskArchives(w.store.RecoverTaskArchiveJobs,
		func() error { return archivefiles.RecoverStages(w.dir, w.store) },
		func() error { return archivefiles.RecoverRestoreStages(w.dir, w.store, w.tasks) },
		func() error { return archivefiles.RecoverDeletePackages(w.dir, w.store) },
	)
}
func archiveEvidenceValues(in []pgdb.TrafficEvidenceSnapshot) []dto.TrafficEvidenceSnapshot {
	out := make([]dto.TrafficEvidenceSnapshot, len(in))
	for i, value := range in {
		out[i] = dto.TrafficEvidenceSnapshot(value)
	}
	return out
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
		runErr = w.deleteTaskArchive(ctx, job)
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
	w.notifyWorker()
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
	if err := w.runtime.DrainArchive(ctx, taskID); err != nil {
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
	fileStage, err := archivefiles.StageFiles(w.dir, job.ID, taskID, task.ExplorationID)
	if err != nil {
		return err
	}
	defer func() {
		if !committed {
			runErr = errors.Join(runErr, fileStage.Rollback())
		}
	}()
	streamPath := filepath.Join(fileStage.PayloadDir(), filepath.FromSlash(dto.TaskArchiveLLMRecordsPath))
	if err := os.MkdirAll(filepath.Dir(streamPath), 0o700); err != nil {
		return err
	}
	streamFile, err := os.OpenFile(streamPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_ = w.store.UpdateTaskArchiveProgress(job.ID, "snapshot_database", 20)
	snapshot, snapshotErr := w.snapshots.SnapshotTaskArchiveWithLLMRecords(job.TaskID, streamFile)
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
		trafficCount, err := w.traffic.ExportHosts(snapshot.Hosts, filepath.Join(fileStage.PayloadDir(), "traffic"))
		if err != nil {
			return err
		}
		snapshot.DataCounts.Traffic = trafficCount
	}
	archivePath := archivefiles.Path(w.dir, job.ID, taskID)
	evidenceSnapshots, err := pgdb.ArchiveEvidenceSnapshots(snapshot)
	if err != nil {
		return err
	}
	if err = w.evidence.CopySnapshots(ctx, archiveEvidenceValues(evidenceSnapshots), filepath.Join(fileStage.PayloadDir(), "evidence")); err != nil {
		return err
	}
	_ = w.store.UpdateTaskArchiveProgress(job.ID, "compress", 50)
	originalSize, compressedSize, checksum, err := archivefiles.WritePackage(archivePath, fileStage.PayloadDir(), snapshot)
	if err != nil {
		return err
	}
	removePackage := true
	defer func() {
		if removePackage {
			_ = os.Remove(archivePath)
		}
	}()
	var trafficStage *traffic.HostDeleteStage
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
	if err := w.store.CompleteTaskArchive(job.ID, snapshot, archivePath, checksum, originalSize, compressedSize); err != nil {
		return err
	}
	committed = true
	removePackage = false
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
	w.runtime.ForgetTask(taskID, job.TaskID)
	return nil
}

func (w *worker) restoreTaskArchive(ctx context.Context, job *pgdb.TaskArchive) (runErr error) {
	if err := archivefiles.ValidatePath(w.dir, job.ArchivePath); err != nil {
		return err
	}
	// A prior attempt may have committed PostgreSQL and files, then failed only
	// while consuming the package. Finish that cleanup without replaying rows.
	if restored, err := w.store.IsTaskArchiveRestored(job.ID); err != nil {
		return err
	} else if restored {
		if err := os.Remove(job.ArchivePath); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := w.store.CompleteTaskArchiveRestore(job.ID); err != nil {
			return err
		}
		w.runtime.LoadRestoredTask(job.TaskID)
		return nil
	}
	_ = w.store.UpdateTaskArchiveProgress(job.ID, "verify_package", 10)
	restoreParent := filepath.Join(archivefiles.Root(w.dir), ".restore")
	if err := os.MkdirAll(restoreParent, 0o700); err != nil {
		return err
	}
	extracted, err := os.MkdirTemp(restoreParent, fmt.Sprintf("%d-", job.ID))
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(extracted) }()
	if err := archivefiles.ExtractPackage(job.ArchivePath, job.SHA256, extracted); err != nil {
		return err
	}
	manifestRaw, err := os.ReadFile(filepath.Join(extracted, "manifest.json"))
	if err != nil {
		return err
	}
	var snapshot dto.TaskArchiveSnapshot
	if err := json.Unmarshal(manifestRaw, &snapshot); err != nil {
		return err
	}
	if snapshot.TaskID != job.TaskID {
		return pgdb.ErrTaskArchiveFormatMismatch
	}
	if err := snapshot.ValidateFormat(); err != nil {
		return err
	}
	evidenceSnapshots, err := pgdb.ArchiveEvidenceSnapshots(&snapshot)
	if err != nil {
		return err
	}
	return w.evidence.WithInstalledSnapshots(ctx, archiveEvidenceValues(evidenceSnapshots), filepath.Join(extracted, "evidence"), func() error {
		return w.restoreTaskArchivePayload(ctx, job, &snapshot, extracted)
	})
}

func (w *worker) restoreTaskArchivePayload(ctx context.Context, job *pgdb.TaskArchive, snapshot *dto.TaskArchiveSnapshot, extracted string) (runErr error) {
	var err error
	var llmRecordsFile *os.File
	relative := snapshot.StreamedTables.LLMRecords
	if err := snapshot.ValidateFormat(); err != nil {
		return err
	}
	if relative != nil {
		llmRecordsFile, err = os.Open(filepath.Join(extracted, filepath.FromSlash(*relative)))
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
	files, err := archivefiles.InstallFiles(w.dir, extracted, strconv.FormatInt(job.TaskID, 10), job.ID)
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
		closeErr := llmRecordsFile.Close()
		llmRecordsFile = nil
		err = errors.Join(err, closeErr)
	} else {
		warnings, err = w.store.RestoreTaskArchive(job.ID, snapshot, job.RemainingTimeoutSeconds)
	}
	if err != nil {
		return err
	}
	for _, warning := range warnings {
		log.Printf("[task-archive] restored task %d with warning: %s", job.TaskID, warning)
	}
	if len(warnings) > 0 {
		if _, err := w.explorations(snapshot.ExplorationID).AppendActivity(pgdb.Activity{
			Worker: "system", Kind: "system", Summary: "任务还原完成，但部分关联已降级", Detail: strings.Join(warnings, "\n"),
		}); err != nil {
			log.Printf("[task-archive] persist restore warnings for task %d: %v", job.TaskID, err)
		}
	}
	databaseRestored = true
	if err := files.Commit(); err != nil {
		return err
	}
	_ = w.store.UpdateTaskArchiveProgress(job.ID, "consume_package", 95)
	if err := os.Remove(job.ArchivePath); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := w.store.CompleteTaskArchiveRestore(job.ID); err != nil {
		return err
	}
	w.runtime.LoadRestoredTask(job.TaskID)
	return nil
}

func (w *worker) deleteTaskArchive(ctx context.Context, job *pgdb.TaskArchive) error {
	if err := archivefiles.ValidatePath(w.dir, job.ArchivePath); err != nil {
		return err
	}
	_ = w.store.UpdateTaskArchiveProgress(job.ID, "stage_package_delete", 35)
	staged, moved, err := archivefiles.StagePackageDelete(job.ArchivePath, job.ID)
	if err != nil {
		return err
	}
	_ = w.store.UpdateTaskArchiveProgress(job.ID, "delete_metadata", 70)
	if err := w.store.DeleteTaskArchiveStub(job.ID); err != nil {
		if moved {
			_ = os.Rename(staged, job.ArchivePath)
		}
		return err
	}
	if moved {
		if err := os.Remove(staged); err != nil && !os.IsNotExist(err) {
			log.Printf("[task-archive] archived task %d metadata deleted; stale package cleanup failed: %v", job.TaskID, err)
		}
	}
	return nil
}

// recoverTaskArchives preserves the existing best-effort job reset. All file
// recovery steps run even if an earlier one fails; any file failure disables
// the worker. File operations retain their domain-specific implementations.
func recoverTaskArchives(jobs, staging, restore, deletes func() error) bool {
	if err := jobs(); err != nil {
		slog.Warn("recover archive jobs", "error", err)
	}
	ready := true
	for _, step := range []struct {
		name string
		run  func() error
	}{
		{"staging", staging}, {"restore", restore}, {"deletes", deletes},
	} {
		if err := step.run(); err != nil {
			slog.Error("recover archive files", "step", step.name, "error", err)
			ready = false
		}
	}
	if !ready {
		slog.Error("archive worker disabled: startup recovery incomplete")
	}
	return ready
}
