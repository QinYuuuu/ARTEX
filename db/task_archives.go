package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

const (
	ArchiveQueued = "archive_queued"
	Archiving     = "archiving"
	ArchiveFailed = "archive_failed"
	ArchiveReady  = "ready"
	RestoreQueued = "restore_queued"
	Restoring     = "restoring"
	RestoreFailed = "restore_failed"
	DeleteQueued  = "delete_queued"
	Deleting      = "deleting"
	DeleteFailed  = "delete_failed"
)

var (
	ErrTaskArchiveNotFound       = errors.New("task archive not found")
	ErrTaskArchiveIneligible     = errors.New("task must be paused or terminal before archiving")
	ErrTaskArchiveQueued         = errors.New("queued task must be paused before archiving")
	ErrTaskArchiveDependent      = errors.New("task is inherited by a live task")
	ErrTaskArchiveState          = errors.New("task archive state does not allow this operation")
	ErrTaskArchiveDeleteBlocked  = errors.New("task archive is required by another archive")
	ErrTaskArchiveFormatMismatch = dto.ErrTaskArchiveFormatMismatch
)

// TaskArchiveData contains rows, ownership and accounting from one transaction.
// Archive encoding and manifest assembly remain component responsibilities.
type TaskArchiveData struct {
	TaskID                 int64
	ExplorationID          int64
	SourceTaskIDs          []int64
	ExclusiveHosts         []string
	ExclusiveAssetIDs      []int64
	Tables                 dto.TaskArchiveTables
	LLMRecordCount         int64
	TokenStatistics        TaskArchiveTokenStatistics
	SkillStatistics        []SkillStat
	MissingSkillStatistics []SkillStat
	ToolCounts             []TaskArchiveCount
	FindingStatistics      TaskArchiveFindingStatistics
}

// TaskArchiveStore owns archive metadata, jobs, transactional reads and restore persistence.
// Stores borrow the application's connection; callers retain lifecycle ownership.
type TaskArchiveStore interface {
	TaskArchiveBlockers() (map[int64]int64, error)
	GetTaskArchive(id int64) (*TaskArchive, error)
	ListTaskArchives(search, state string, page, size int) (TaskArchivePage, error)
	QueueTaskArchive(taskID int64) (*TaskArchive, error)
	QueueTaskArchiveRestore(id int64) (*TaskArchive, error)
	QueueTaskArchiveDelete(id int64) (*TaskArchive, error)
	RecoverTaskArchiveJobs() error
	ClaimTaskArchiveJob(ctx context.Context) (*TaskArchive, error)
	UpdateTaskArchiveProgress(id int64, phase string, progress int) error
	AppendTaskArchiveWarning(id int64, warning string) error
	IsTaskArchiveRestored(id int64) (bool, error)
	FailTaskArchiveJob(id int64, activeState string, cause error) error
	ReadTaskArchive(ctx context.Context, taskID int64, llmRecords chan<- dto.TaskArchiveLLMRecord) (*TaskArchiveData, error)
	CompleteTaskArchive(archiveID int64, snapshot *dto.TaskArchiveSnapshot, archivePath, sha256 string, originalSize, compressedSize int64) error
	RestoreTaskArchive(archiveID int64, snapshot *dto.TaskArchiveSnapshot, remainingTimeoutSeconds int64) ([]string, error)
	RestoreTaskArchiveWithLLMRecords(archiveID int64, snapshot *dto.TaskArchiveSnapshot, remainingTimeoutSeconds int64, llmRecords io.Reader) ([]string, error)
	CompleteTaskArchiveRestore(archiveID int64) error
	DeleteTaskArchiveStub(archiveID int64) error
	ArchivedTaskAggregates() ([]TaskArchiveAggregate, error)
}

type taskArchiveStoreImpl struct {
	executor bun.IDB
}

var _ TaskArchiveStore = (*taskArchiveStoreImpl)(nil)

// NewTaskArchiveStore borrows the initialized shared connection.
func NewTaskArchiveStore() TaskArchiveStore {
	return NewTaskArchiveStoreWithDB(GetDB())
}

// NewTaskArchiveStoreWithDB borrows an independently owned connection without
// opening another pool or initializing schema.
func NewTaskArchiveStoreWithDB(db *DB) TaskArchiveStore {
	store := &taskArchiveStoreImpl{}
	if db != nil {
		store.executor = db.Core
	}
	return store
}

func (d *taskArchiveStoreImpl) core() (bun.IDB, error) {
	if d.executor == nil {
		return nil, ErrDBUninitialized
	}
	return d.executor, nil
}

// TaskArchive is the compact PostgreSQL record retained while a task is cold.
// Sensitive profile configuration and API keys are intentionally absent.
type TaskArchive struct {
	ID                      int64           `json:"id"`
	TaskID                  int64           `json:"task_id"`
	State                   string          `json:"state"`
	Phase                   string          `json:"phase"`
	Progress                int             `json:"progress"`
	Error                   string          `json:"error,omitempty"`
	Warnings                json.RawMessage `json:"warnings"`
	FormatVersion           int             `json:"format_version"`
	ArchivePath             string          `json:"-"`
	SHA256                  string          `json:"sha256,omitempty" bun:"sha256"`
	OriginalSize            int64           `json:"original_size"`
	CompressedSize          int64           `json:"compressed_size"`
	TaskName                string          `json:"task_name"`
	TaskDescription         string          `json:"task_description"`
	TaskGoal                string          `json:"task_goal"`
	OriginalStatus          string          `json:"original_status"`
	CategoryIDSnapshot      *int64          `json:"category_id,omitempty"`
	CategoryNameSnapshot    string          `json:"category_name,omitempty"`
	SourceTaskIDs           []int64         `json:"source_task_ids" bun:"source_task_ids,array"`
	RemainingTimeoutSeconds int64           `json:"remaining_timeout_seconds"`
	DataCounts              json.RawMessage `json:"data_counts"`
	AggregateStats          json.RawMessage `json:"aggregate_stats"`
	ArchivedAt              *time.Time      `json:"archived_at,omitempty"`
	RequestedAt             time.Time       `json:"requested_at"`
	CreatedAt               time.Time       `json:"created_at"`
	UpdatedAt               time.Time       `json:"updated_at"`
}

// AfterScanRow keeps the JSON defaults for legacy archive metadata.
func (a *TaskArchive) AfterScanRow(context.Context) error {
	if len(a.Warnings) == 0 {
		a.Warnings = json.RawMessage("[]")
	}
	if len(a.DataCounts) == 0 {
		a.DataCounts = json.RawMessage("{}")
	}
	if len(a.AggregateStats) == 0 {
		a.AggregateStats = json.RawMessage("{}")
	}
	return nil
}

func liveArchiveDependents(core bun.IDB) *bun.SelectQuery {
	return core.NewSelect().TableExpr("task_relations AS relation").
		Join("JOIN tasks AS child ON child.id = relation.task_id AND child.deleted_at IS NULL")
}

func archivedDependents(tx bun.Tx, archiveID, taskID int64) *bun.SelectQuery {
	return tx.NewSelect().Table("task_archives").Column("task_id").
		Where("id <> ?", archiveID).Where("? = ANY(source_task_ids)", taskID)
}

func checkArchiveDependency(ctx context.Context, blockers *bun.SelectQuery, blocked error) error {
	var dependent int64
	err := blockers.Limit(1).Scan(ctx, &dependent)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("%w: task %d", blocked, dependent)
}

// A child queued ahead of its source will be compacted first by the FIFO worker.
// Use the same condition for the task list and the locked enqueue check.
func archiveBlockers(core bun.IDB) *bun.SelectQuery {
	return liveArchiveDependents(core).
		Join("LEFT JOIN task_archives AS pending ON pending.task_id = child.id").
		Where("pending.id IS NULL OR pending.state NOT IN (?, ?)", ArchiveQueued, Archiving)
}

func (d *taskArchiveStoreImpl) TaskArchiveBlockers() (map[int64]int64, error) {
	core, err := d.core()
	if err != nil {
		return nil, err
	}
	var rows []struct{ SourceTaskID, DependentID int64 }
	err = archiveBlockers(core).Column("relation.source_task_id").ColumnExpr("MIN(child.id) AS dependent_id").
		Group("relation.source_task_id").Scan(context.Background(), &rows)
	if err != nil {
		return nil, err
	}
	blockers := make(map[int64]int64, len(rows))
	for _, row := range rows {
		blockers[row.SourceTaskID] = row.DependentID
	}
	return blockers, nil
}

type TaskArchivePage struct {
	Items []TaskArchive `json:"items"`
	Total int           `json:"total"`
	Page  int           `json:"page"`
	Size  int           `json:"size"`
}

func (d *taskArchiveStoreImpl) GetTaskArchive(id int64) (*TaskArchive, error) {
	core, err := d.core()
	if err != nil {
		return nil, err
	}
	var item TaskArchive
	err = core.NewSelect().Model(&item).Where("id = ?", id).Scan(context.Background())
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func (d *taskArchiveStoreImpl) ListTaskArchives(search, state string, page, size int) (TaskArchivePage, error) {
	if size <= 0 || size > 100 {
		size = 20
	}
	out := TaskArchivePage{Page: max(page, 1), Size: size}
	core, err := d.core()
	if err != nil {
		return out, err
	}
	ctx := context.Background()
	search, state = strings.TrimSpace(search), strings.TrimSpace(state)
	q := core.NewSelect().Model(&out.Items).Err(postgresTextError(search, state))
	if search != "" {
		pattern := "%" + search + "%"
		q.Where("task_id::text ILIKE ? OR task_name ILIKE ? OR task_description ILIKE ?", pattern, pattern, pattern)
	}
	if state != "" {
		q.Where("state = ?", state)
	}
	out.Total, err = q.Count(ctx)
	if err != nil {
		return out, err
	}
	// Bun's Offset narrows to int32. Preserve large page numbers.
	err = q.OrderExpr("COALESCE(archived_at, requested_at) DESC, id DESC LIMIT ? OFFSET ?",
		size, int64(out.Page-1)*int64(size)).Scan(ctx)
	return out, err
}

// Use Bun's transaction lifecycle for both pooled connections and savepoints.
// An unconditional deferred rollback would target an already released savepoint.
func (d *taskArchiveStoreImpl) runArchiveJobTx(
	ctx context.Context, work func(context.Context, bun.Tx) (*TaskArchive, error),
) (*TaskArchive, error) {
	core, err := d.core()
	if err != nil {
		return nil, err
	}
	var job *TaskArchive
	err = core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var err error
		job, err = work(ctx, tx)
		return err
	})
	return job, err
}

// QueueTaskArchive validates lifecycle and direct inheritance while holding the
// task row. A failed archive can be explicitly retried through the same API.
func (d *taskArchiveStoreImpl) QueueTaskArchive(taskID int64) (*TaskArchive, error) {
	return d.runArchiveJobTx(context.Background(), func(ctx context.Context, tx bun.Tx) (*TaskArchive, error) {
		return queueTaskArchive(ctx, tx, taskID)
	})
}

func queueTaskArchive(ctx context.Context, tx bun.Tx, taskID int64) (*TaskArchive, error) {
	var task struct {
		Name, Description, Goal, Status string
		CategoryID                      *int64
		CategoryName                    string
		Paused, Queued                  bool
		DeadlineAt                      *time.Time
	}
	err := tx.NewSelect().TableExpr("tasks AS t").
		Column("t.name", "t.description", "t.goal", "t.status", "t.category_id", "t.paused", "t.queued", "t.deadline_at").
		ColumnExpr("c.name AS category_name").
		Join("LEFT JOIN task_categories AS c ON c.id = t.category_id").
		Where("t.id = ?", taskID).Where("t.deleted_at IS NULL").For("UPDATE OF t").Scan(ctx, &task)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrTaskArchiveNotFound
	}
	if err != nil {
		return nil, err
	}
	if task.Queued {
		return nil, ErrTaskArchiveQueued
	}
	if !task.Paused && !IsTerminal(task.Status) {
		return nil, ErrTaskArchiveIneligible
	}
	blockers := archiveBlockers(tx).Column("child.id").Where("relation.source_task_id = ?", taskID)
	if err := checkArchiveDependency(ctx, blockers, ErrTaskArchiveDependent); err != nil {
		return nil, err
	}
	sources := []int64{}
	if err := taskSourceIDsQuery(tx, taskID).Scan(ctx, &sources); err != nil {
		return nil, err
	}
	var remaining int64
	if task.Paused && task.DeadlineAt != nil {
		remaining = max(0, int64(time.Until(*task.DeadlineAt).Seconds()))
	}
	values := map[string]any{
		"task_id": taskID, "state": ArchiveQueued, "phase": "queued", "progress": 0, "error": "", "warnings": "[]",
		"format_version": dto.TaskArchiveFormatVersion, "task_name": task.Name, "task_description": task.Description,
		"task_goal": task.Goal, "original_status": task.Status, "category_id_snapshot": task.CategoryID,
		"category_name_snapshot": task.CategoryName, "source_task_ids": pgdialect.Array(sources),
		"remaining_timeout_seconds": remaining, "requested_at": bun.Safe("now()"),
	}
	// Only failed jobs re-enter the queue. Keep the original snapshot and
	// warnings on retry, and the original FIFO position on duplicate requests.
	insert := tx.NewInsert().Table("task_archives").Model(&values).On("CONFLICT (task_id) DO UPDATE")
	for _, field := range []string{"state", "phase", "progress", "error", "format_version", "requested_at"} {
		col := bun.Ident(field)
		insert.Set("? = CASE WHEN task_archives.state = ? THEN EXCLUDED.? ELSE task_archives.? END", col, ArchiveFailed, col, col)
	}
	var item TaskArchive
	if err := insert.Returning("*").Scan(ctx, &item); err != nil {
		return nil, err
	}
	if item.State != ArchiveQueued && item.State != ArchiveFailed {
		return nil, fmt.Errorf("%w: current state %s", ErrTaskArchiveState, item.State)
	}
	return &item, nil
}

func queueArchiveOperation(ctx context.Context, core bun.IDB, id int64, state, retry string) (*TaskArchive, error) {
	var item TaskArchive
	err := core.NewUpdate().Table("task_archives").
		Set("state = ?", state).Set("phase = 'queued'").Set("progress = 0").Set("error = ''").Set("requested_at = now()").
		Where("id = ?", id).Where("state IN (?, ?)", ArchiveReady, retry).Returning("*").Scan(ctx, &item)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrTaskArchiveState
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func (d *taskArchiveStoreImpl) QueueTaskArchiveRestore(id int64) (*TaskArchive, error) {
	core, err := d.core()
	if err != nil {
		return nil, err
	}
	return queueArchiveOperation(context.Background(), core, id, RestoreQueued, RestoreFailed)
}

func (d *taskArchiveStoreImpl) QueueTaskArchiveDelete(id int64) (*TaskArchive, error) {
	return d.runArchiveJobTx(context.Background(), func(ctx context.Context, tx bun.Tx) (*TaskArchive, error) {
		var taskID int64
		err := tx.NewSelect().Table("task_archives").Column("task_id").Where("id = ?", id).
			Where("state IN (?, ?)", ArchiveReady, DeleteFailed).For("UPDATE").Scan(ctx, &taskID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrTaskArchiveState
		}
		if err != nil {
			return nil, err
		}
		blockers := archivedDependents(tx, id, taskID).Where("state NOT IN (?, ?)", DeleteQueued, Deleting)
		if err := checkArchiveDependency(ctx, blockers, ErrTaskArchiveDeleteBlocked); err != nil {
			return nil, err
		}
		return queueArchiveOperation(ctx, tx, id, DeleteQueued, DeleteFailed)
	})
}

// RecoverTaskArchiveJobs keeps restore/delete resumable after an unclean shutdown.
// Interrupted archives require explicit retry to avoid a startup crash loop.
func (d *taskArchiveStoreImpl) RecoverTaskArchiveJobs() error {
	core, err := d.core()
	if err != nil {
		return err
	}
	_, err = core.NewUpdate().Table("task_archives").
		Set("state = CASE state WHEN ? THEN ? WHEN ? THEN ? WHEN ? THEN ? ELSE state END",
			Archiving, ArchiveFailed, Restoring, RestoreQueued, Deleting, DeleteQueued).
		Set("phase = 'interrupted'").
		Set("error = CASE WHEN state = ? THEN ? ELSE '' END", Archiving, "上次归档进程异常退出，请手动重试").
		Where("state IN (?, ?, ?)", Archiving, Restoring, Deleting).Exec(context.Background())
	return err
}

// ClaimTaskArchiveJob claims the oldest unlocked job. Selection and transition
// share a transaction so a second caller cannot claim the same row.
func (d *taskArchiveStoreImpl) ClaimTaskArchiveJob(ctx context.Context) (*TaskArchive, error) {
	return d.runArchiveJobTx(ctx, func(ctx context.Context, tx bun.Tx) (*TaskArchive, error) {
		var id int64
		var queued string
		err := tx.NewSelect().Table("task_archives").Column("id", "state").
			Where("state IN (?, ?, ?)", ArchiveQueued, RestoreQueued, DeleteQueued).
			Order("requested_at", "id").Limit(1).For("UPDATE SKIP LOCKED").Scan(ctx, &id, &queued)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		active := map[string]string{ArchiveQueued: Archiving, RestoreQueued: Restoring, DeleteQueued: Deleting}[queued]
		var item TaskArchive
		err = tx.NewUpdate().Table("task_archives").Set("state = ?", active).Set("phase = 'starting'").Set("progress = 1").
			Where("id = ?", id).Returning("*").Scan(ctx, &item)
		if err != nil {
			return nil, err
		}
		return &item, nil
	})
}

func (d *taskArchiveStoreImpl) UpdateTaskArchiveProgress(id int64, phase string, progress int) error {
	core, err := d.core()
	if err != nil {
		return err
	}
	_, err = core.NewUpdate().Table("task_archives").Set("phase = ?", phase).Set("progress = ?", min(100, max(0, progress))).
		Where("id = ?", id).Err(postgresTextError(phase)).Exec(context.Background())
	return err
}

func (d *taskArchiveStoreImpl) AppendTaskArchiveWarning(id int64, warning string) error {
	if strings.TrimSpace(warning) == "" {
		return nil
	}
	core, err := d.core()
	if err != nil {
		return err
	}
	_, err = core.NewUpdate().Table("task_archives").Set("warnings = warnings || jsonb_build_array(?::text)", warning).
		Where("id = ?", id).Err(postgresTextError(warning)).Exec(context.Background())
	return err
}

func (d *taskArchiveStoreImpl) IsTaskArchiveRestored(id int64) (bool, error) {
	core, err := d.core()
	if err != nil {
		return false, err
	}
	var restored bool
	err = core.NewSelect().TableExpr("task_archives AS archive").
		ColumnExpr("task.deleted_at IS NULL AND task.archived_at IS NULL").
		Join("JOIN tasks AS task ON task.id = archive.task_id").Where("archive.id = ?", id).
		Scan(context.Background(), &restored)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrTaskArchiveNotFound
	}
	return restored, err
}

func (d *taskArchiveStoreImpl) FailTaskArchiveJob(id int64, activeState string, cause error) error {
	failed := map[string]string{Archiving: ArchiveFailed, Restoring: RestoreFailed, Deleting: DeleteFailed}[activeState]
	if failed == "" {
		return fmt.Errorf("unknown active archive state %q", activeState)
	}
	message := "unknown archive failure"
	if cause != nil {
		message = cause.Error()
	}
	core, err := d.core()
	if err != nil {
		return err
	}
	_, err = core.NewUpdate().Table("task_archives").Set("state = ?", failed).Set("phase = 'failed'").Set("error = ?", message).
		Where("id = ?", id).Err(postgresTextError(message)).Exec(context.Background())
	return err
}

// ReadTaskArchive reads task rows, ownership and accounting from one repeatable
// PostgreSQL snapshot. Task-owned writes must be quiescent at the server barrier.
// A non-nil llmRecords channel streams rows instead of retaining them in Tables.
// This method closes the channel on every exit. The consumer must drain it or
// cancel ctx, then wait for this method to finish before using the result.
func (d *taskArchiveStoreImpl) ReadTaskArchive(ctx context.Context, taskID int64, llmRecords chan<- dto.TaskArchiveLLMRecord) (*TaskArchiveData, error) {
	if llmRecords != nil {
		defer close(llmRecords)
	}
	core, err := d.core()
	if err != nil {
		return nil, err
	}
	var data *TaskArchiveData
	opts := &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	err = core.RunInTx(ctx, opts, func(ctx context.Context, tx bun.Tx) error {
		var err error
		data, err = d.readArchiveSnapshot(ctx, tx, taskID, llmRecords)
		return err
	})
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (d *taskArchiveStoreImpl) readArchiveSnapshot(ctx context.Context, tx bun.Tx, taskID int64, llmRecords chan<- dto.TaskArchiveLLMRecord) (*TaskArchiveData, error) {
	if err := coordinateWithSchemaMigration(ctx, tx); err != nil {
		return nil, err
	}
	var expID int64
	if err := tx.NewSelect().Table("tasks").Column("exploration_id").
		Where("id = ?", taskID).Where("deleted_at IS NULL").Scan(ctx, &expID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrTaskArchiveNotFound
		}
		return nil, err
	}
	data := &TaskArchiveData{TaskID: taskID, ExplorationID: expID}
	var err error
	data.Tables, err = d.archiveTables(ctx, tx, taskID, expID)
	if err != nil {
		return nil, err
	}
	data.Tables.LLMRecords, data.LLMRecordCount, err = d.archiveLLMRecords(ctx, tx, taskID, llmRecords)
	if err != nil {
		return nil, err
	}
	data.TokenStatistics, err = d.archiveTaskTokenStatistics(ctx, tx, taskID, expID)
	if err != nil {
		return nil, err
	}
	data.SkillStatistics, err = d.archiveTaskSkillStatistics(ctx, tx, taskID, expID, true)
	if err != nil {
		return nil, err
	}
	data.MissingSkillStatistics, err = d.archiveTaskSkillStatistics(ctx, tx, taskID, expID, false)
	if err != nil {
		return nil, err
	}
	data.ToolCounts, err = d.archiveTaskToolCounts(ctx, tx, taskID, expID)
	if err != nil {
		return nil, err
	}
	data.FindingStatistics, err = d.archiveTaskFindingStatistics(ctx, tx, taskID, expID)
	if err != nil {
		return nil, err
	}

	exclusiveAssetIDs, exclusiveHosts, err := d.archiveExclusiveMetadata(ctx, tx, taskID, expID)
	if err != nil {
		return nil, err
	}
	var sources []int64
	if err := taskSourceIDsQuery(tx, taskID).Scan(ctx, &sources); err != nil {
		return nil, err
	}
	data.SourceTaskIDs = sources
	data.ExclusiveHosts, data.ExclusiveAssetIDs = exclusiveHosts, exclusiveAssetIDs
	return data, nil
}

// Use the same ownership checks when taking the snapshot and when deleting
// candidates under the asset and anchor locks.
func exclusiveArchiveAssets(tx bun.Tx, taskID int64) func(bun.QueryBuilder) bun.QueryBuilder {
	return func(q bun.QueryBuilder) bun.QueryBuilder {
		return q.Where("asset.company_id IS NULL").
			Where("NOT EXISTS (?)", tx.NewSelect().TableExpr("tasks AS task").ColumnExpr("1").
				Where("task.id <> ?", taskID).Where("task.deleted_at IS NULL").Where("task.id = ANY(asset.task_ids)")).
			Where("NOT EXISTS (?)", tx.NewSelect().TableExpr("exploration_anchors AS anchor").ColumnExpr("1").
				Join("JOIN exploration_nodes AS node ON node.id = anchor.node_id").
				Join("JOIN tasks AS task ON task.exploration_id = node.exploration_id").
				Where("anchor.asset_id = asset.id").Where("task.id <> ?", taskID).Where("task.deleted_at IS NULL"))
	}
}

func (d *taskArchiveStoreImpl) archiveExclusiveMetadata(ctx context.Context, tx bun.Tx, taskID, expID int64) ([]int64, []string, error) {
	assets := &assetStoreImpl{core: tx}
	exclusiveHosts, err := assets.HostsForTaskDeletion(taskID, expID)
	if err != nil {
		return nil, nil, err
	}
	var exclusiveIDs []int64
	if err := tx.NewSelect().With("candidate", d.archiveAssetIDsQuery(tx, taskID, expID)).
		TableExpr("assets AS asset").Column("asset.id").Join("JOIN candidate ON candidate.id = asset.id").
		ApplyQueryBuilder(exclusiveArchiveAssets(tx, taskID)).
		Order("asset.id").Scan(ctx, &exclusiveIDs); err != nil {
		return nil, nil, err
	}
	return exclusiveIDs, exclusiveHosts, nil
}

// TaskArchiveAggregate is the compact, non-sensitive statistics section of a
// cold archive manifest. Fields are additive so older archive formats remain
// readable when new dashboard dimensions are introduced.
type TaskArchiveAggregate struct {
	TokenProfiles     []ProfileUsage    `json:"token_profiles"`
	TokenDaily        []ProfileDayUsage `json:"token_daily"`
	Skills            map[string]int    `json:"skills"`
	SkillStats        []SkillStat       `json:"skill_stats"`
	MissingSkillStats []SkillStat       `json:"missing_skill_stats"`
	Tools             map[string]int    `json:"tools"`
	FindingStats      FindingStats      `json:"finding_stats"`
}

// ArchivedTaskAggregates reads persisted summaries for tasks currently archived.
// Combining them with live ledger statistics belongs to the statistics component.
func (d *taskArchiveStoreImpl) ArchivedTaskAggregates() ([]TaskArchiveAggregate, error) {
	core, err := d.core()
	if err != nil {
		return nil, err
	}
	rows, err := core.NewSelect().TableExpr("task_archives AS archive").Column("archive.aggregate_stats").
		Join("JOIN tasks AS task ON task.id = archive.task_id").Where("task.archived_at IS NOT NULL").Rows(context.Background())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskArchiveAggregate{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var item TaskArchiveAggregate
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

type TaskArchiveTokenStatistics struct {
	Totals   TaskArchiveTokenTotals
	Profiles []ProfileUsage
	Daily    []ProfileDayUsage
}

type TaskArchiveFindingStatistics struct {
	Counts  []TaskArchiveCount
	Summary FindingStats
}

type TaskArchiveTokenTotals = dto.TaskArchiveTokenTotals

type TaskArchiveCount struct {
	Name  string
	Count int64
}

func (d *taskArchiveStoreImpl) archiveTaskTokenStatistics(ctx context.Context, tx bun.Tx, taskID, expID int64) (TaskArchiveTokenStatistics, error) {
	var stats TaskArchiveTokenStatistics
	usage := func() *bun.SelectQuery {
		return tx.NewSelect().Table("llm_usage").
			Where("COALESCE(task_id, '') = ? OR exploration_id = ?", strconv.FormatInt(taskID, 10), expID)
	}
	if err := usageTotals(usage()).Scan(ctx, &stats.Totals); err != nil {
		return TaskArchiveTokenStatistics{}, err
	}
	if err := usageProfiles(usage()).ColumnExpr("1 AS tasks").Scan(ctx, &stats.Profiles); err != nil {
		return TaskArchiveTokenStatistics{}, err
	}
	err := usageDays(usage()).Scan(ctx, &stats.Daily)
	return stats, err
}

func (d *taskArchiveStoreImpl) archiveTaskSkillStatistics(ctx context.Context, tx bun.Tx, taskID, expID int64, found bool) ([]SkillStat, error) {
	tasks := 0
	if found {
		tasks = 1
	}
	rows, err := tx.NewSelect().Table("skill_usage").Column("skill").ColumnExpr("count(*) AS calls, ? AS tasks", tasks).
		ColumnExpr("COALESCE(array_agg(DISTINCT agent_key) FILTER (WHERE agent_key IS NOT NULL), ARRAY[]::text[]) AS agents").
		ColumnExpr("max(ts) AS last_used").Where("task_id = ? OR exploration_id = ?", taskID, expID).
		Where("found = ?", found).Group("skill").Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stats := []SkillStat{}
	for rows.Next() {
		var stat SkillStat
		if err := rows.Scan(&stat.Skill, &stat.Calls, &stat.Tasks, pgdialect.Array(&stat.Agents), &stat.LastUsed); err != nil {
			return nil, err
		}
		stats = append(stats, stat)
	}
	return stats, rows.Err()
}

func (d *taskArchiveStoreImpl) archiveTaskToolCounts(ctx context.Context, tx bun.Tx, taskID, expID int64) ([]TaskArchiveCount, error) {
	var counts []TaskArchiveCount
	err := tx.NewSelect().Table("tool_usage").ColumnExpr("tool_key AS name, count(*) AS count").
		Where("task_id = ? OR exploration_id = ?", taskID, expID).Group("tool_key").Scan(ctx, &counts)
	return counts, err
}

func (d *taskArchiveStoreImpl) archiveTaskFindingStatistics(ctx context.Context, tx bun.Tx, taskID, expID int64) (TaskArchiveFindingStatistics, error) {
	var stats TaskArchiveFindingStatistics
	if err := tx.NewSelect().Table("findings").
		ColumnExpr("COALESCE(NULLIF(severity,''),'unknown') AS name, count(*) AS count").
		Where("task_id = ?", taskID).Group("severity").Scan(ctx, &stats.Counts); err != nil {
		return TaskArchiveFindingStatistics{}, err
	}
	totals := &stats.Summary
	err := tx.NewSelect().Table("findings").Where("task_id = ?", taskID).
		ColumnExpr(`count(*), count(*) FILTER (WHERE status='pending'),
 count(*) FILTER (WHERE severity='critical'), count(*) FILTER (WHERE severity='high'),
 count(*) FILTER (WHERE severity='medium'), count(*) FILTER (WHERE severity='low'),
 COALESCE(array_agg(DISTINCT vulnclass) FILTER (WHERE vulnclass<>''), ARRAY[]::text[])`).
		Scan(ctx, &totals.Total, &totals.Pending, &totals.Critical, &totals.High, &totals.Medium, &totals.Low, pgdialect.Array(&totals.VulnClasses))
	return stats, err
}
