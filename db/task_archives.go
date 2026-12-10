package db

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/uptrace/bun"
)

const (
	TaskArchiveFormatVersion       = 3
	TaskArchiveLegacyFormatVersion = 1
	TaskArchiveLLMRecordsPath      = "database/llm_records.ndjson"
)

func IsTaskArchiveFormatSupported(version int) bool {
	return version >= TaskArchiveLegacyFormatVersion && version <= TaskArchiveFormatVersion
}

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
	ErrTaskArchiveFormatMismatch = errors.New("task archive format is not supported")
)

// TaskArchiveStore owns archive metadata, jobs, snapshots and restore persistence.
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
	SnapshotTaskArchive(taskID int64) (*TaskArchiveSnapshot, error)
	SnapshotTaskArchiveWithLLMRecords(taskID int64, llmRecords io.Writer) (*TaskArchiveSnapshot, error)
	CompleteTaskArchive(archiveID int64, snapshot *TaskArchiveSnapshot, archivePath, sha256 string, originalSize, compressedSize int64) error
	RestoreTaskArchive(archiveID int64, snapshot *TaskArchiveSnapshot, remainingTimeoutSeconds int64) ([]string, error)
	RestoreTaskArchiveWithLLMRecords(archiveID int64, snapshot *TaskArchiveSnapshot, remainingTimeoutSeconds int64, llmRecords io.Reader) ([]string, error)
	CompleteTaskArchiveRestore(archiveID int64) error
	DeleteTaskArchiveStub(archiveID int64) error
	ArchivedTaskAggregates() ([]TaskArchiveAggregate, error)
}

type taskArchiveStoreImpl struct {
	db *DB
}

var _ TaskArchiveStore = (*taskArchiveStoreImpl)(nil)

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

// TaskArchiveSnapshot is serialized into manifest.json inside the cold package.
// Small tables remain JSON arrays in Tables. Large v2 tables are streamed to
// package files listed in StreamedTables so their size is not bounded by memory.
type TaskArchiveSnapshot struct {
	FormatVersion     int                        `json:"format_version"`
	CreatedAt         time.Time                  `json:"created_at"`
	TaskID            int64                      `json:"task_id"`
	ExplorationID     int64                      `json:"exploration_id"`
	SourceTaskIDs     []int64                    `json:"source_task_ids"`
	Hosts             []string                   `json:"hosts"`
	ExclusiveHosts    []string                   `json:"exclusive_hosts"`
	ExclusiveAssetIDs []int64                    `json:"exclusive_asset_ids"`
	Tables            map[string]json.RawMessage `json:"tables"`
	StreamedTables    map[string]string          `json:"streamed_tables,omitempty"`
	DataCounts        map[string]int64           `json:"data_counts"`
	AggregateStats    map[string]any             `json:"aggregate_stats"`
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
		taskID, ArchiveQueued, TaskArchiveFormatVersion, name, description, goal, status,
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

func queryArchiveRows(ctx context.Context, core bun.IDB, inner *bun.SelectQuery) (json.RawMessage, int64, error) {
	// Do not aggregate the result in PostgreSQL. A jsonb array has a hard limit
	// of 256 MiB for its elements, which large LLM request/response histories can
	// exceed even though every individual record is valid. Reading row JSON in
	// order also avoids building a second copy of the full table in PostgreSQL.
	rows, err := core.NewSelect().ColumnExpr("row_to_json(row_data)::text").
		TableExpr("(?) AS row_data", inner).Rows(ctx)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	return encodeArchiveRows(rows)
}

func encodeArchiveRows(rows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}) (json.RawMessage, int64, error) {
	var output bytes.Buffer
	output.WriteByte('[')
	var count int64
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, 0, err
		}
		if count > 0 {
			output.WriteByte(',')
		}
		output.Write(raw)
		count++
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	output.WriteByte(']')
	return json.RawMessage(output.Bytes()), count, nil
}

func writeArchiveRows(rows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}, writer io.Writer) (int64, error) {
	var count int64
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return 0, err
		}
		if written, err := writer.Write(raw); err != nil {
			return 0, err
		} else if written != len(raw) {
			return 0, io.ErrShortWrite
		}
		if written, err := io.WriteString(writer, "\n"); err != nil {
			return 0, err
		} else if written != 1 {
			return 0, io.ErrShortWrite
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	return count, nil
}

func streamArchiveRows(ctx context.Context, core bun.IDB, writer io.Writer, inner *bun.SelectQuery) (int64, error) {
	rows, err := core.NewSelect().ColumnExpr("row_to_json(row_data)::text").
		TableExpr("(?) AS row_data", inner).Rows(ctx)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	return writeArchiveRows(rows, writer)
}

func rawRowCount(raw json.RawMessage) int64 {
	var rows []json.RawMessage
	if json.Unmarshal(raw, &rows) != nil {
		return 0
	}
	return int64(len(rows))
}

func archiveAssetIDsQuery(core bun.IDB, taskID, expID int64) *bun.SelectQuery {
	return core.NewSelect().Table("assets").Column("id").Where("? = ANY(task_ids)", taskID).
		Union(core.NewSelect().Table("task_asset_links").Column("asset_id").Where("task_id = ?", taskID)).
		Union(core.NewSelect().TableExpr("exploration_anchors AS anchor").Column("anchor.asset_id").
			Join("JOIN exploration_nodes AS node ON node.id = anchor.node_id").Where("node.exploration_id = ?", expID)).
		Union(core.NewSelect().TableExpr("findings AS finding").ColumnExpr("value::bigint").
			Join("CROSS JOIN LATERAL jsonb_array_elements_text(CASE WHEN jsonb_typeof(finding.asset_ids) = 'array' THEN finding.asset_ids ELSE '[]'::jsonb END) AS value").
			Where("finding.task_id = ?", taskID).Where("value ~ '^[0-9]+$'"))
}

// SnapshotTaskArchive reads one repeatable PostgreSQL snapshot. Task-owned Agent
// writes are already quiescent at the server barrier; repeatable-read also keeps
// the asset and accounting views mutually consistent during serialization.
func (d *taskArchiveStoreImpl) SnapshotTaskArchive(taskID int64) (*TaskArchiveSnapshot, error) {
	return d.snapshotTaskArchive(taskID, nil)
}

// SnapshotTaskArchiveWithLLMRecords streams the heavyweight record history to
// llmRecords while all other task-owned data is read from the same repeatable
// PostgreSQL snapshot.
func (d *taskArchiveStoreImpl) SnapshotTaskArchiveWithLLMRecords(taskID int64, llmRecords io.Writer) (*TaskArchiveSnapshot, error) {
	if llmRecords == nil {
		return nil, errors.New("nil LLM record archive writer")
	}
	return d.snapshotTaskArchive(taskID, llmRecords)
}

func (d *taskArchiveStoreImpl) snapshotTaskArchive(taskID int64, llmRecords io.Writer) (*TaskArchiveSnapshot, error) {
	if err := d.initialized(); err != nil {
		return nil, err
	}
	ctx := context.Background()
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
	tables := make(map[string]json.RawMessage)
	taskKey := strconv.FormatInt(taskID, 10)
	queries := []struct {
		name  string
		query *bun.SelectQuery
	}{
		{"tasks", tx.NewSelect().Table("tasks").Where("id = ?", taskID)},
		{"explorations", tx.NewSelect().Table("explorations").Where("id = ?", expID)},
		{"exploration_nodes", tx.NewSelect().Table("exploration_nodes").Where("exploration_id = ?", expID).Order("id")},
		{"exploration_edges", tx.NewSelect().Table("exploration_edges").Where("exploration_id = ?", expID).Order("src_id", "dst_id")},
		{"exploration_anchors", tx.NewSelect().TableExpr("exploration_anchors AS anchor").ColumnExpr("anchor.*").
			Join("JOIN exploration_nodes AS node ON node.id = anchor.node_id").Where("node.exploration_id = ?", expID).Order("node_id", "asset_id")},
		{"task_constraints", tx.NewSelect().Table("task_constraints").Where("exploration_id = ?", expID).Order("id")},
		{"activity", tx.NewSelect().Table("activity").Where("exploration_id = ?", expID).Order("id")},
		{"task_relations", tx.NewSelect().Table("task_relations").Where("task_id = ?", taskID).Order("created_at", "source_task_id")},
		{"task_asset_links", tx.NewSelect().Table("task_asset_links").Where("task_id = ?", taskID).Order("asset_id")},
		{"task_llm_profiles", tx.NewSelect().Table("task_llm_profiles").Where("task_id = ?", taskID).Order("position")},
		{"task_scope", tx.NewSelect().Table("task_scope").Where("task_id = ?", taskID).Order("id")},
		{"findings", tx.NewSelect().Table("findings").Where("task_id = ?", taskID).Order("id")},
		{"finding_traffic_bindings", tx.NewSelect().TableExpr("finding_traffic_bindings AS b").ColumnExpr("b.*").
			Join("JOIN findings AS f ON f.id = b.finding_id").Where("f.task_id = ?", taskID).Order("b.finding_id", "b.position", "b.id")},
		{"traffic_evidence_snapshots", tx.NewSelect().TableExpr("traffic_evidence_snapshots AS s").ColumnExpr("s.*").
			Where("EXISTS (?)", tx.NewSelect().TableExpr("finding_traffic_bindings AS b").ColumnExpr("1").
				Join("JOIN findings AS f ON f.id = b.finding_id").Where("b.snapshot_id = s.id").Where("f.task_id = ?", taskID)).Order("s.id")},
		{"llm_records", tx.NewSelect().Table("llm_records").Where("COALESCE(task_id, '') = ?", taskKey).Order("id")},
		{"llm_usage", tx.NewSelect().Table("llm_usage").Where("COALESCE(task_id, '') = ? OR exploration_id = ?", taskKey, expID).Order("id")},
		{"skill_usage", tx.NewSelect().Table("skill_usage").Where("task_id = ? OR exploration_id = ?", taskID, expID).Order("id")},
		{"tool_usage", tx.NewSelect().Table("tool_usage").Where("task_id = ? OR exploration_id = ?", taskID, expID).Order("id")},
		{"intercept_pending", tx.NewSelect().Table("intercept_pending").Where("COALESCE(task_id, '') = ?", taskKey).Order("id")},
		{"side_question_sessions", tx.NewSelect().Table("side_question_sessions").Where("task_id = ?", taskID).Order("session_key")},
		{"side_question_requests", tx.NewSelect().TableExpr("side_question_requests AS r").ColumnExpr("r.*").
			Join("JOIN side_question_sessions AS s ON s.session_key = r.session_key").Where("s.task_id = ?", taskID).Order("r.ordinal")},
		{"assets", tx.NewSelect().TableExpr("assets AS asset").ColumnExpr("asset.*").Where("asset.id IN (?)", archiveAssetIDsQuery(tx, taskID, expID)).Order("asset.id")},
	}
	counts := make(map[string]int64, len(queries))
	streamedTables := map[string]string{}
	for _, query := range queries {
		if query.name == "llm_records" && llmRecords != nil {
			count, err := streamArchiveRows(ctx, tx, llmRecords, query.query)
			if err != nil {
				return nil, fmt.Errorf("snapshot %s: %w", query.name, err)
			}
			tables[query.name] = json.RawMessage("[]")
			counts[query.name] = count
			streamedTables[query.name] = TaskArchiveLLMRecordsPath
			continue
		}
		raw, count, err := queryArchiveRows(ctx, tx, query.query)
		if err != nil {
			return nil, fmt.Errorf("snapshot %s: %w", query.name, err)
		}
		tables[query.name] = raw
		counts[query.name] = count
	}

	assetIDs, exclusiveAssetIDs, hosts, exclusiveHosts, err := archiveAssetMetadata(ctx, tx, taskID, expID, tables["assets"])
	if err != nil {
		return nil, err
	}
	_ = assetIDs // retained in the assets table payload; only exclusive ids need a side channel.
	var sources []int64
	if err := tx.NewSelect().Table("task_relations").Column("source_task_id").
		Where("task_id = ?", taskID).Order("created_at", "source_task_id").Scan(ctx, &sources); err != nil {
		return nil, err
	}
	stats, err := taskArchiveAggregates(ctx, tx, taskID, expID)
	if err != nil {
		return nil, err
	}
	snapshot := &TaskArchiveSnapshot{
		FormatVersion: TaskArchiveFormatVersion, CreatedAt: time.Now().UTC(), TaskID: taskID,
		ExplorationID: expID, SourceTaskIDs: sources, Hosts: hosts, ExclusiveHosts: exclusiveHosts,
		ExclusiveAssetIDs: exclusiveAssetIDs, Tables: tables, StreamedTables: streamedTables,
		DataCounts: counts, AggregateStats: stats,
	}
	return snapshot, tx.Commit()
}

func archiveAssetMetadata(ctx context.Context, core bun.IDB, taskID, expID int64, assetRows json.RawMessage) ([]int64, []int64, []string, []string, error) {
	var rows []map[string]any
	if err := json.Unmarshal(assetRows, &rows); err != nil {
		return nil, nil, nil, nil, err
	}
	allHosts := map[string]struct{}{}
	assetIDs := make([]int64, 0, len(rows))
	for _, row := range rows {
		if id, ok := jsonInt64(row["id"]); ok {
			assetIDs = append(assetIDs, id)
		}
		for _, key := range []string{"domain", "ip"} {
			if value, _ := row[key].(string); strings.TrimSpace(value) != "" {
				allHosts[strings.ToLower(strings.TrimSpace(value))] = struct{}{}
			}
		}
		if rawURL, _ := row["url"].(string); rawURL != "" {
			if parsed, err := url.Parse(rawURL); err == nil && parsed.Hostname() != "" {
				allHosts[strings.ToLower(parsed.Hostname())] = struct{}{}
			}
		}
	}
	exclusiveHosts, err := hostsForTaskDeletion(taskDeletionHostsQuery(core, taskID, expID))
	if err != nil {
		return nil, nil, nil, nil, err
	}
	var exclusiveIDs []int64
	if err := core.NewSelect().With("candidate", archiveAssetIDsQuery(core, taskID, expID)).
		TableExpr("assets AS asset").Column("asset.id").Join("JOIN candidate ON candidate.id = asset.id").
		Where("asset.company_id IS NULL").
		Where("NOT EXISTS (?)", core.NewSelect().TableExpr("tasks AS task").ColumnExpr("1").
			Where("task.id <> ?", taskID).Where("task.deleted_at IS NULL").Where("task.id = ANY(asset.task_ids)")).
		Where("NOT EXISTS (?)", core.NewSelect().TableExpr("exploration_anchors AS anchor").ColumnExpr("1").
			Join("JOIN exploration_nodes AS node ON node.id = anchor.node_id").
			Join("JOIN tasks AS task ON task.exploration_id = node.exploration_id").
			Where("anchor.asset_id = asset.id").Where("task.id <> ?", taskID).Where("task.deleted_at IS NULL")).
		Order("asset.id").Scan(ctx, &exclusiveIDs); err != nil {
		return nil, nil, nil, nil, err
	}
	hosts := make([]string, 0, len(allHosts))
	for host := range allHosts {
		hosts = append(hosts, host)
	}
	sort.Strings(hosts)
	return assetIDs, exclusiveIDs, hosts, exclusiveHosts, nil
}

func taskArchiveAggregates(ctx context.Context, core bun.IDB, taskID, expID int64) (map[string]any, error) {
	usage := func() *bun.SelectQuery {
		return core.NewSelect().Table("llm_usage").
			Where("COALESCE(task_id, '') = ? OR exploration_id = ?", strconv.FormatInt(taskID, 10), expID)
	}
	stats := map[string]any{}
	var calls, input, output, cacheRead, cacheWrite int64
	if err := usage().ColumnExpr("count(*), COALESCE(sum(input_tokens),0), COALESCE(sum(output_tokens),0), COALESCE(sum(cache_read),0), COALESCE(sum(cache_write),0)").
		Scan(ctx, &calls, &input, &output, &cacheRead, &cacheWrite); err != nil {
		return nil, err
	}
	stats["tokens"] = map[string]int64{"calls": calls, "input_tokens": input, "output_tokens": output, "cache_read_tokens": cacheRead, "cache_write_tokens": cacheWrite}
	array := func(query *bun.SelectQuery) *bun.SelectQuery {
		return core.NewSelect().TableExpr("(?) AS x", query).ColumnExpr("COALESCE(jsonb_agg(to_jsonb(x)), '[]'::jsonb)")
	}
	object := func(query *bun.SelectQuery) *bun.SelectQuery {
		return core.NewSelect().TableExpr("(?) AS x", query).ColumnExpr("COALESCE(jsonb_object_agg(name, n), '{}'::jsonb)")
	}
	skills := func(found bool) *bun.SelectQuery {
		tasks := 0
		if found {
			tasks = 1
		}
		return core.NewSelect().Table("skill_usage").Column("skill").ColumnExpr("count(*) AS calls, ? AS tasks", tasks).
			ColumnExpr("COALESCE(array_agg(DISTINCT agent_key) FILTER (WHERE agent_key IS NOT NULL), ARRAY[]::text[]) AS agents").
			ColumnExpr("max(ts) AS last_used").Where("task_id = ? OR exploration_id = ?", taskID, expID).
			Where("found = ?", found).Group("skill")
	}
	for _, item := range []struct {
		name  string
		query *bun.SelectQuery
	}{
		{"token_profiles", array(usage().ColumnExpr("COALESCE(profile_name,'') AS profile_name, count(*) AS calls, 1 AS tasks").
			ColumnExpr("COALESCE(sum(input_tokens),0) AS input_tokens, COALESCE(sum(output_tokens),0) AS output_tokens").
			ColumnExpr("COALESCE(sum(cache_read),0) AS cache_read_tokens, COALESCE(sum(cache_write),0) AS cache_write_tokens").
			Group("profile_name").OrderExpr("sum(input_tokens) + sum(output_tokens) DESC"))},
		{"token_daily", array(usage().ColumnExpr("COALESCE(profile_name,'') AS profile_name, to_char(ts AT TIME ZONE 'UTC','YYYY-MM-DD') AS date").
			ColumnExpr("COALESCE(sum(input_tokens),0) AS input_tokens, COALESCE(sum(output_tokens),0) AS output_tokens, COALESCE(sum(cache_read),0) AS cache_read_tokens").
			Group("profile_name", "date").Order("date"))},
		{"skills", object(core.NewSelect().Table("skill_usage").ColumnExpr("skill AS name, count(*) AS n").
			Where("task_id = ? OR exploration_id = ?", taskID, expID).Where("found").Group("skill"))},
		{"skill_stats", array(skills(true))},
		{"missing_skill_stats", array(skills(false))},
		{"tools", object(core.NewSelect().Table("tool_usage").ColumnExpr("tool_key AS name, count(*) AS n").
			Where("task_id = ? OR exploration_id = ?", taskID, expID).Group("tool_key"))},
		{"findings", object(core.NewSelect().Table("findings").ColumnExpr("COALESCE(NULLIF(severity,''),'unknown') AS name, count(*) AS n").
			Where("task_id = ?", taskID).Group("severity"))},
		{"finding_stats", core.NewSelect().Table("findings").Where("task_id = ?", taskID).
			ColumnExpr(`jsonb_build_object(
 'total',count(*),'pending',count(*) FILTER (WHERE status='pending'),
 'critical',count(*) FILTER (WHERE severity='critical'),'high',count(*) FILTER (WHERE severity='high'),
 'medium',count(*) FILTER (WHERE severity='medium'),'low',count(*) FILTER (WHERE severity='low'),
 'vulnclasses',COALESCE(jsonb_agg(DISTINCT vulnclass) FILTER (WHERE vulnclass<>''),'[]'::jsonb))`)},
	} {
		var raw []byte
		if err := item.query.Scan(ctx, &raw); err != nil {
			return nil, err
		}
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		stats[item.name] = value
	}
	return stats, nil
}

func jsonInt64(value any) (int64, bool) {
	switch value := value.(type) {
	case float64:
		return int64(value), value == float64(int64(value))
	case json.Number:
		id, err := value.Int64()
		return id, err == nil
	case string:
		id, err := strconv.ParseInt(value, 10, 64)
		return id, err == nil
	default:
		return 0, false
	}
}
