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
	db *DB
}

var _ TaskArchiveStore = (*taskArchiveStoreImpl)(nil)

// NewTaskArchiveStore borrows the initialized shared connection.
func NewTaskArchiveStore() TaskArchiveStore {
	return NewTaskArchiveStoreWithDB(GetDB())
}

// NewTaskArchiveStoreWithDB borrows an independently owned connection without
// opening another pool or initializing schema.
func NewTaskArchiveStoreWithDB(db *DB) TaskArchiveStore {
	return &taskArchiveStoreImpl{db: db}
}

func (d *taskArchiveStoreImpl) initialized() error {
	if d.db == nil || d.db.DB == nil || d.db.Core == nil {
		return ErrDBUninitialized
	}
	return nil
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
	SHA256                  string          `json:"sha256,omitempty"`
	OriginalSize            int64           `json:"original_size"`
	CompressedSize          int64           `json:"compressed_size"`
	TaskName                string          `json:"task_name"`
	TaskDescription         string          `json:"task_description"`
	TaskGoal                string          `json:"task_goal"`
	OriginalStatus          string          `json:"original_status"`
	CategoryIDSnapshot      *int64          `json:"category_id,omitempty"`
	CategoryNameSnapshot    string          `json:"category_name,omitempty"`
	SourceTaskIDs           []int64         `json:"source_task_ids"`
	RemainingTimeoutSeconds int64           `json:"remaining_timeout_seconds"`
	DataCounts              json.RawMessage `json:"data_counts"`
	AggregateStats          json.RawMessage `json:"aggregate_stats"`
	ArchivedAt              *time.Time      `json:"archived_at,omitempty"`
	RequestedAt             time.Time       `json:"requested_at"`
	CreatedAt               time.Time       `json:"created_at"`
	UpdatedAt               time.Time       `json:"updated_at"`
}

// TaskArchiveBlockers returns one live direct dependent for every source task
// that cannot currently be archived. Dependents already queued for archiving do
// not block their source because the FIFO worker will compact them first.
func (d *taskArchiveStoreImpl) TaskArchiveBlockers() (map[int64]int64, error) {
	if err := d.initialized(); err != nil {
		return nil, err
	}
	rows, err := d.db.Query(`SELECT relation.source_task_id, MIN(child.id)
FROM task_relations relation
JOIN tasks child ON child.id=relation.task_id AND child.deleted_at IS NULL
LEFT JOIN task_archives pending ON pending.task_id=child.id
WHERE pending.id IS NULL OR pending.state NOT IN ('archive_queued','archiving')
GROUP BY relation.source_task_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	blockers := map[int64]int64{}
	for rows.Next() {
		var sourceID, dependentID int64
		if err := rows.Scan(&sourceID, &dependentID); err != nil {
			return nil, err
		}
		blockers[sourceID] = dependentID
	}
	return blockers, rows.Err()
}

type TaskArchivePage struct {
	Items []TaskArchive `json:"items"`
	Total int           `json:"total"`
	Page  int           `json:"page"`
	Size  int           `json:"size"`
}

func scanTaskArchive(sc interface{ Scan(...any) error }) (*TaskArchive, error) {
	var item TaskArchive
	var sources string
	err := sc.Scan(
		&item.ID, &item.TaskID, &item.State, &item.Phase, &item.Progress, &item.Error,
		&item.Warnings, &item.FormatVersion, &item.ArchivePath, &item.SHA256,
		&item.OriginalSize, &item.CompressedSize, &item.TaskName, &item.TaskDescription,
		&item.TaskGoal, &item.OriginalStatus, &item.CategoryIDSnapshot,
		&item.CategoryNameSnapshot, &sources, &item.RemainingTimeoutSeconds,
		&item.DataCounts, &item.AggregateStats, &item.ArchivedAt, &item.RequestedAt,
		&item.CreatedAt, &item.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(sources), &item.SourceTaskIDs); err != nil {
		return nil, err
	}
	if len(item.Warnings) == 0 {
		item.Warnings = json.RawMessage("[]")
	}
	if len(item.DataCounts) == 0 {
		item.DataCounts = json.RawMessage("{}")
	}
	if len(item.AggregateStats) == 0 {
		item.AggregateStats = json.RawMessage("{}")
	}
	return &item, nil
}

const taskArchiveCols = `id, task_id, state, phase, progress, COALESCE(error,''), warnings,
format_version, COALESCE(archive_path,''), COALESCE(sha256,''), original_size,
compressed_size, COALESCE(task_name,''), COALESCE(task_description,''),
COALESCE(task_goal,''), COALESCE(original_status,''), category_id_snapshot,
COALESCE(category_name_snapshot,''), array_to_json(source_task_ids)::text,
remaining_timeout_seconds, data_counts, aggregate_stats, archived_at,
requested_at, created_at, updated_at`

func (d *taskArchiveStoreImpl) GetTaskArchive(id int64) (*TaskArchive, error) {
	if err := d.initialized(); err != nil {
		return nil, err
	}
	item, err := scanTaskArchive(d.db.QueryRow(`SELECT `+taskArchiveCols+` FROM task_archives WHERE id=$1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return item, err
}

func (d *taskArchiveStoreImpl) ListTaskArchives(search, state string, page, size int) (TaskArchivePage, error) {
	if page < 1 {
		page = 1
	}
	if size <= 0 || size > 100 {
		size = 20
	}
	search = strings.TrimSpace(search)
	state = strings.TrimSpace(state)
	where := `WHERE ($1='' OR task_id::text ILIKE '%'||$1||'%' OR task_name ILIKE '%'||$1||'%' OR task_description ILIKE '%'||$1||'%')
AND ($2='' OR state=$2)`
	var out TaskArchivePage
	out.Page, out.Size = page, size
	if err := d.initialized(); err != nil {
		return out, err
	}
	if err := d.db.QueryRow(`SELECT count(*) FROM task_archives `+where, search, state).Scan(&out.Total); err != nil {
		return out, err
	}
	rows, err := d.db.Query(`SELECT `+taskArchiveCols+` FROM task_archives `+where+`
ORDER BY COALESCE(archived_at, requested_at) DESC, id DESC LIMIT $3 OFFSET $4`, search, state, size, (page-1)*size)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		item, err := scanTaskArchive(rows)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, *item)
	}
	return out, rows.Err()
}

// QueueTaskArchive validates lifecycle and direct inheritance while holding the
// task row. A failed archive can be explicitly retried through the same API.
func (d *taskArchiveStoreImpl) QueueTaskArchive(taskID int64) (*TaskArchive, error) {
	if err := d.initialized(); err != nil {
		return nil, err
	}
	tx, err := d.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck
	var name, description, goal, status, categoryName string
	var categoryID *int64
	var paused, queued bool
	var deadline *time.Time
	err = tx.QueryRow(`SELECT COALESCE(t.name,''), t.description, t.goal, t.status,
 t.category_id, COALESCE(c.name,''), t.paused, t.queued, t.deadline_at
FROM tasks t LEFT JOIN task_categories c ON c.id=t.category_id
WHERE t.id=$1 AND t.deleted_at IS NULL FOR UPDATE OF t`, taskID).Scan(
		&name, &description, &goal, &status, &categoryID, &categoryName, &paused, &queued, &deadline,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrTaskArchiveNotFound
	}
	if err != nil {
		return nil, err
	}
	if queued {
		return nil, ErrTaskArchiveQueued
	}
	if !paused && !IsTerminal(status) {
		return nil, ErrTaskArchiveIneligible
	}
	var dependent int64
	err = tx.QueryRow(`SELECT child.id FROM task_relations relation
JOIN tasks child ON child.id=relation.task_id AND child.deleted_at IS NULL
LEFT JOIN task_archives pending ON pending.task_id=child.id
WHERE relation.source_task_id=$1
  AND (pending.id IS NULL OR pending.state NOT IN ('archive_queued','archiving'))
LIMIT 1`, taskID).Scan(&dependent)
	if err == nil {
		return nil, fmt.Errorf("%w: task %d", ErrTaskArchiveDependent, dependent)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	var sources []int64
	rows, err := tx.Query(`SELECT source_task_id FROM task_relations WHERE task_id=$1 ORDER BY created_at, source_task_id`, taskID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		sources = append(sources, id)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if sources == nil {
		sources = []int64{}
	}
	remaining := int64(0)
	if paused && deadline != nil {
		remaining = int64(time.Until(*deadline).Seconds())
		if remaining < 0 {
			remaining = 0
		}
	}
	_, err = tx.Exec(`INSERT INTO task_archives(
 task_id,state,phase,progress,error,warnings,format_version,task_name,
 task_description,task_goal,original_status,category_id_snapshot,
 category_name_snapshot,source_task_ids,remaining_timeout_seconds,requested_at)
VALUES ($1,$2,'queued',0,'','[]',$3,$4,$5,$6,$7,$8,$9,$10,$11,now())
	ON CONFLICT (task_id) DO UPDATE SET
	 state=CASE WHEN task_archives.state IN ('archive_failed') THEN EXCLUDED.state ELSE task_archives.state END,
	 phase=CASE WHEN task_archives.state IN ('archive_failed') THEN 'queued' ELSE task_archives.phase END,
	 progress=CASE WHEN task_archives.state IN ('archive_failed') THEN 0 ELSE task_archives.progress END,
	 error=CASE WHEN task_archives.state IN ('archive_failed') THEN '' ELSE task_archives.error END,
	 format_version=CASE WHEN task_archives.state IN ('archive_failed') THEN EXCLUDED.format_version ELSE task_archives.format_version END,
	 requested_at=CASE WHEN task_archives.state IN ('archive_failed') THEN now() ELSE task_archives.requested_at END`,
		taskID, ArchiveQueued, dto.TaskArchiveFormatVersion, name, description, goal, status,
		categoryID, categoryName, sources, remaining)
	if err != nil {
		return nil, err
	}
	item, err := scanTaskArchive(tx.QueryRow(`SELECT `+taskArchiveCols+` FROM task_archives WHERE task_id=$1`, taskID))
	if err != nil {
		return nil, err
	}
	if item.State != ArchiveQueued && item.State != ArchiveFailed {
		return nil, fmt.Errorf("%w: current state %s", ErrTaskArchiveState, item.State)
	}
	return item, tx.Commit()
}

func (d *taskArchiveStoreImpl) QueueTaskArchiveRestore(id int64) (*TaskArchive, error) {
	if err := d.initialized(); err != nil {
		return nil, err
	}
	item, err := scanTaskArchive(d.db.QueryRow(`UPDATE task_archives
SET state=$2, phase='queued', progress=0, error='', requested_at=now()
WHERE id=$1 AND state IN ('ready','restore_failed') RETURNING `+taskArchiveCols, id, RestoreQueued))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrTaskArchiveState
	}
	return item, err
}

func (d *taskArchiveStoreImpl) QueueTaskArchiveDelete(id int64) (*TaskArchive, error) {
	if err := d.initialized(); err != nil {
		return nil, err
	}
	tx, err := d.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck
	var taskID int64
	if err := tx.QueryRow(`SELECT task_id FROM task_archives WHERE id=$1 AND state IN ('ready','delete_failed') FOR UPDATE`, id).Scan(&taskID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrTaskArchiveState
		}
		return nil, err
	}
	var dependent int64
	err = tx.QueryRow(`SELECT task_id FROM task_archives
WHERE id<>$1 AND $2=ANY(source_task_ids) AND state NOT IN ('delete_queued','deleting') LIMIT 1`, id, taskID).Scan(&dependent)
	if err == nil {
		return nil, fmt.Errorf("%w: task %d", ErrTaskArchiveDeleteBlocked, dependent)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	item, err := scanTaskArchive(tx.QueryRow(`UPDATE task_archives
SET state=$2, phase='queued', progress=0, error='', requested_at=now()
WHERE id=$1 RETURNING `+taskArchiveCols, id, DeleteQueued))
	if err != nil {
		return nil, err
	}
	return item, tx.Commit()
}

// RecoverTaskArchiveJobs keeps restore/delete resumable after an unclean shutdown.
// An interrupted archive requires an explicit retry: automatic startup retries can
// otherwise form a crash loop when the prior process was killed by resource limits.
func (d *taskArchiveStoreImpl) RecoverTaskArchiveJobs() error {
	if err := d.initialized(); err != nil {
		return err
	}
	_, err := d.db.Exec(`UPDATE task_archives SET
	 state=CASE state WHEN 'archiving' THEN 'archive_failed'
	                  WHEN 'restoring' THEN 'restore_queued'
	                  WHEN 'deleting' THEN 'delete_queued' ELSE state END,
	 phase='interrupted',
	 error=CASE WHEN state='archiving' THEN '上次归档进程异常退出，请手动重试' ELSE '' END
	WHERE state IN ('archiving','restoring','deleting')`)
	return err
}

// ClaimTaskArchiveJob claims one persistent FIFO item for the single archive
// worker. It returns nil when the queue is empty.
func (d *taskArchiveStoreImpl) ClaimTaskArchiveJob(ctx context.Context) (*TaskArchive, error) {
	if err := d.initialized(); err != nil {
		return nil, err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck
	var id int64
	var queuedState string
	err = tx.QueryRowContext(ctx, `SELECT id,state FROM task_archives
WHERE state IN ('archive_queued','restore_queued','delete_queued')
ORDER BY requested_at,id FOR UPDATE SKIP LOCKED LIMIT 1`).Scan(&id, &queuedState)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	active := map[string]string{ArchiveQueued: Archiving, RestoreQueued: Restoring, DeleteQueued: Deleting}[queuedState]
	item, err := scanTaskArchive(tx.QueryRowContext(ctx, `UPDATE task_archives
SET state=$2,phase='starting',progress=1,error='' WHERE id=$1 RETURNING `+taskArchiveCols, id, active))
	if err != nil {
		return nil, err
	}
	return item, tx.Commit()
}

func (d *taskArchiveStoreImpl) UpdateTaskArchiveProgress(id int64, phase string, progress int) error {
	if progress < 0 {
		progress = 0
	}
	if progress > 100 {
		progress = 100
	}
	if err := d.initialized(); err != nil {
		return err
	}
	_, err := d.db.Exec(`UPDATE task_archives SET phase=$2,progress=$3 WHERE id=$1`, id, phase, progress)
	return err
}

func (d *taskArchiveStoreImpl) AppendTaskArchiveWarning(id int64, warning string) error {
	if strings.TrimSpace(warning) == "" {
		return nil
	}
	if err := d.initialized(); err != nil {
		return err
	}
	_, err := d.db.Exec(`UPDATE task_archives SET warnings=warnings || jsonb_build_array($2::text) WHERE id=$1`, id, warning)
	return err
}

func (d *taskArchiveStoreImpl) IsTaskArchiveRestored(id int64) (bool, error) {
	var restored bool
	if err := d.initialized(); err != nil {
		return false, err
	}
	err := d.db.QueryRow(`SELECT task.deleted_at IS NULL AND task.archived_at IS NULL
FROM task_archives archive JOIN tasks task ON task.id=archive.task_id WHERE archive.id=$1`, id).Scan(&restored)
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
	if err := d.initialized(); err != nil {
		return err
	}
	_, err := d.db.Exec(`UPDATE task_archives SET state=$2,phase='failed',error=$3 WHERE id=$1`, id, failed, message)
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
	if err := d.initialized(); err != nil {
		return nil, err
	}
	tx, err := d.db.Core.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck
	if err := coordinateWithSchemaMigration(tx.Tx); err != nil {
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
	if err := tx.NewSelect().Table("task_relations").Column("source_task_id").
		Where("task_id = ?", taskID).Order("created_at", "source_task_id").Scan(ctx, &sources); err != nil {
		return nil, err
	}
	data.SourceTaskIDs = sources
	data.ExclusiveHosts, data.ExclusiveAssetIDs = exclusiveHosts, exclusiveAssetIDs
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return data, nil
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
		Where("asset.company_id IS NULL").
		Where("NOT EXISTS (?)", tx.NewSelect().TableExpr("tasks AS task").ColumnExpr("1").
			Where("task.id <> ?", taskID).Where("task.deleted_at IS NULL").Where("task.id = ANY(asset.task_ids)")).
		Where("NOT EXISTS (?)", tx.NewSelect().TableExpr("exploration_anchors AS anchor").ColumnExpr("1").
			Join("JOIN exploration_nodes AS node ON node.id = anchor.node_id").
			Join("JOIN tasks AS task ON task.exploration_id = node.exploration_id").
			Where("anchor.asset_id = asset.id").Where("task.id <> ?", taskID).Where("task.deleted_at IS NULL")).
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
	if err := d.initialized(); err != nil {
		return nil, err
	}
	rows, err := d.db.Core.NewSelect().TableExpr("task_archives AS archive").Column("archive.aggregate_stats").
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
	totals := &stats.Totals
	if err := usage().ColumnExpr("count(*), COALESCE(sum(input_tokens),0), COALESCE(sum(output_tokens),0), COALESCE(sum(cache_read),0), COALESCE(sum(cache_write),0)").
		Scan(ctx, &totals.Calls, &totals.InputTokens, &totals.OutputTokens, &totals.CacheReadTokens, &totals.CacheWriteTokens); err != nil {
		return TaskArchiveTokenStatistics{}, err
	}
	if err := usage().ColumnExpr("COALESCE(profile_name,'') AS profile_name, count(*) AS calls, 1 AS tasks").
		ColumnExpr("COALESCE(sum(input_tokens),0) AS input_tokens, COALESCE(sum(output_tokens),0) AS output_tokens").
		ColumnExpr("COALESCE(sum(cache_read),0) AS cache_read_tokens, COALESCE(sum(cache_write),0) AS cache_write_tokens").
		Group("profile_name").OrderExpr("sum(input_tokens) + sum(output_tokens) DESC").Scan(ctx, &stats.Profiles); err != nil {
		return TaskArchiveTokenStatistics{}, err
	}
	err := usage().ColumnExpr("COALESCE(profile_name,'') AS profile_name, to_char(ts AT TIME ZONE 'UTC','YYYY-MM-DD') AS date").
		ColumnExpr("COALESCE(sum(input_tokens),0) AS input_tokens, COALESCE(sum(output_tokens),0) AS output_tokens, COALESCE(sum(cache_read),0) AS cache_read_tokens").
		Group("profile_name", "date").Order("date").Scan(ctx, &stats.Daily)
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
