package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/uptrace/bun/dialect/pgdialect"
)

// CompleteTaskArchive performs the hot-store compaction only after the external
// package has been fully written and checksummed. The task/exploration rows remain
// as minimal ID stubs; all heavyweight task-owned rows move into the package.
func (d *taskArchiveStoreImpl) CompleteTaskArchive(
	archiveID int64,
	snapshot *dto.TaskArchiveSnapshot,
	archivePath, sha256 string,
	originalSize, compressedSize int64,
) error {
	if snapshot == nil || snapshot.FormatVersion != dto.TaskArchiveFormatVersion {
		return ErrTaskArchiveFormatMismatch
	}
	countsRaw, err := json.Marshal(snapshot.DataCounts)
	if err != nil {
		return err
	}
	statsRaw, err := json.Marshal(snapshot.AggregateStats)
	if err != nil {
		return err
	}
	if err := d.initialized(); err != nil {
		return err
	}
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	if err := coordinateWithSchemaMigration(tx); err != nil {
		return err
	}
	taskID, expID, err := d.lockTaskArchive(tx, archiveID, Archiving)
	if err != nil {
		return err
	}
	if taskID != snapshot.TaskID || expID != snapshot.ExplorationID {
		return fmt.Errorf("%w: archive snapshot identity/state mismatch", ErrTaskArchiveState)
	}
	var dependent int64
	err = tx.QueryRow(`SELECT child.id FROM task_relations relation
JOIN tasks child ON child.id=relation.task_id AND child.deleted_at IS NULL
WHERE relation.source_task_id=$1 LIMIT 1`, taskID).Scan(&dependent)
	if err == nil {
		return fmt.Errorf("%w: task %d", ErrTaskArchiveDependent, dependent)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err := d.compactTaskArchiveData(tx, taskID, expID, snapshot.ExclusiveAssetIDs); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE task_archives SET
	 state=$2,phase='ready',progress=100,error='',archive_path=$3,sha256=$4,
	 original_size=$5,compressed_size=$6,data_counts=$7,aggregate_stats=$8,
	 format_version=$9,archived_at=now(),warnings='[]'
WHERE id=$1`, archiveID, ArchiveReady, archivePath, sha256, originalSize, compressedSize,
		string(countsRaw), string(statsRaw), snapshot.FormatVersion); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *taskArchiveStoreImpl) lockTaskArchive(tx *sql.Tx, archiveID int64, expectedState string) (int64, int64, error) {
	var taskID, expID int64
	var state string
	if err := tx.QueryRow(`SELECT archive.task_id,task.exploration_id,archive.state
FROM task_archives archive JOIN tasks task ON task.id=archive.task_id
WHERE archive.id=$1 FOR UPDATE OF archive,task`, archiveID).Scan(&taskID, &expID, &state); err != nil {
		return 0, 0, err
	}
	if state != expectedState {
		return 0, 0, fmt.Errorf("%w: expected %s, got %s", ErrTaskArchiveState, expectedState, state)
	}
	return taskID, expID, nil
}

func (d *taskArchiveStoreImpl) compactTaskArchiveData(tx *sql.Tx, taskID, expID int64, exclusiveAssetIDs []int64) error {
	// Prevent task/asset ownership from changing while exclusivity is rechecked.
	if _, err := tx.Exec(`LOCK TABLE assets, exploration_anchors IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM intercept_pending WHERE COALESCE(task_id,'')=$1`, strconv.FormatInt(taskID, 10)); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM llm_records WHERE COALESCE(task_id,'')=$1`, strconv.FormatInt(taskID, 10)); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM llm_usage WHERE COALESCE(task_id,'')=$1 OR exploration_id=$2`, strconv.FormatInt(taskID, 10), expID); err != nil {
		return err
	}
	for _, table := range []string{"skill_usage", "tool_usage"} {
		if _, err := tx.Exec(`DELETE FROM `+table+` WHERE task_id=$1 OR exploration_id=$2`, taskID, expID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM side_question_sessions WHERE task_id=$1`, taskID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM findings WHERE task_id=$1`, taskID); err != nil {
		return err
	}
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{`DELETE FROM task_relations WHERE task_id=$1 OR source_task_id=$1`, []any{taskID}},
		{`DELETE FROM task_asset_links WHERE task_id=$1`, []any{taskID}},
		{`DELETE FROM task_llm_profiles WHERE task_id=$1`, []any{taskID}},
		{`DELETE FROM task_scope WHERE task_id=$1`, []any{taskID}},
		{`DELETE FROM task_constraints WHERE exploration_id=$1`, []any{expID}},
		{`DELETE FROM activity WHERE exploration_id=$1`, []any{expID}},
		{`DELETE FROM exploration_nodes WHERE exploration_id=$1`, []any{expID}},
	} {
		if _, err := tx.Exec(statement.query, statement.args...); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE assets SET task_ids=array_remove(task_ids,$1) WHERE $1=ANY(task_ids)`, taskID); err != nil {
		return err
	}
	if len(exclusiveAssetIDs) > 0 {
		if _, err := tx.Exec(`DELETE FROM assets asset
WHERE asset.id=ANY($2::bigint[]) AND asset.company_id IS NULL
AND NOT EXISTS (SELECT 1 FROM tasks task WHERE task.id<>$1 AND task.deleted_at IS NULL AND task.id=ANY(asset.task_ids))
AND NOT EXISTS (
 SELECT 1 FROM exploration_anchors anchor JOIN exploration_nodes node ON node.id=anchor.node_id
 JOIN tasks task ON task.exploration_id=node.exploration_id
 WHERE anchor.asset_id=asset.id AND task.id<>$1 AND task.deleted_at IS NULL
)`, taskID, exclusiveAssetIDs); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE explorations SET description='',goal='',status='open' WHERE id=$1`, expID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE tasks SET
 name='',category_id=NULL,description='',goal='',paused=true,queued=false,queued_at=NULL,queue_mode='',
 llm_profile_id=NULL,active_llm_profile_id=NULL,llm_chain_revision=llm_chain_revision+1,
 company_id=NULL,parent_ref=NULL,timeout_seconds=0,coverage_enabled=true,pinned_at=NULL,
 first_run_at=NULL,deadline_at=NULL,archived_at=now(),deleted_at=now()
WHERE id=$1`, taskID); err != nil {
		return err
	}
	return nil
}

// RestoreTaskArchive restores PostgreSQL rows from a verified manifest. It is
// idempotent for accounting/traffic retry scenarios and returns non-fatal
// warnings for global objects that intentionally are not recreated.
func (d *taskArchiveStoreImpl) RestoreTaskArchive(archiveID int64, snapshot *dto.TaskArchiveSnapshot, remainingTimeoutSeconds int64) ([]string, error) {
	return d.restoreTaskArchive(archiveID, snapshot, remainingTimeoutSeconds, nil)
}

// RestoreTaskArchiveWithLLMRecords restores a v2 package whose heavyweight LLM
// record history is stored as a sequence of JSON objects outside manifest.json.
func (d *taskArchiveStoreImpl) RestoreTaskArchiveWithLLMRecords(
	archiveID int64,
	snapshot *dto.TaskArchiveSnapshot,
	remainingTimeoutSeconds int64,
	llmRecords io.Reader,
) ([]string, error) {
	if llmRecords == nil {
		return nil, errors.New("nil streamed LLM record reader")
	}
	return d.restoreTaskArchive(archiveID, snapshot, remainingTimeoutSeconds, llmRecords)
}

func (d *taskArchiveStoreImpl) restoreTaskArchive(
	archiveID int64,
	snapshot *dto.TaskArchiveSnapshot,
	remainingTimeoutSeconds int64,
	llmRecords io.Reader,
) ([]string, error) {
	if err := snapshot.ValidateFormat(); err != nil {
		return nil, err
	}
	streamedLLMRecords := snapshot.StreamedTables.LLMRecords
	if streamedLLMRecords != nil && llmRecords == nil {
		return nil, fmt.Errorf("%w: streamed LLM records are missing", ErrTaskArchiveFormatMismatch)
	}
	if err := d.initialized(); err != nil {
		return nil, err
	}
	tx, err := d.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck
	if err := coordinateWithSchemaMigration(tx); err != nil {
		return nil, err
	}
	taskID, expID, err := d.lockTaskArchive(tx, archiveID, Restoring)
	if err != nil {
		return nil, err
	}
	if taskID != snapshot.TaskID || expID != snapshot.ExplorationID {
		return nil, fmt.Errorf("%w: restore snapshot identity/state mismatch", ErrTaskArchiveState)
	}
	warnings := []string{}
	assetMap, assetWarnings, err := d.restoreArchiveAssets(tx, taskID, snapshot.Tables.Assets)
	if err != nil {
		return nil, err
	}
	warnings = append(warnings, assetWarnings...)

	taskWarnings, err := d.restoreArchivedTask(tx, snapshot, taskID, expID, remainingTimeoutSeconds)
	if err != nil {
		return nil, err
	}
	warnings = append(warnings, taskWarnings...)

	remappedTables, err := remapArchiveAssetReferences(snapshot.Tables, assetMap)
	if err != nil {
		return nil, err
	}
	// Insert graph rows in foreign-key order. The archived stub has no graph rows,
	// so an ID conflict signals external corruption and must stop the restore.
	if len(remappedTables.ExplorationNodes) > 0 {
		if _, err := d.db.Core.NewInsert().Conn(tx).Model(&remappedTables.ExplorationNodes).ModelTableExpr("exploration_nodes").Exec(context.Background()); err != nil {
			return nil, fmt.Errorf("restore exploration_nodes: %w", err)
		}
	}
	if len(remappedTables.ExplorationEdges) > 0 {
		if _, err := d.db.Core.NewInsert().Conn(tx).Model(&remappedTables.ExplorationEdges).ModelTableExpr("exploration_edges").Exec(context.Background()); err != nil {
			return nil, fmt.Errorf("restore exploration_edges: %w", err)
		}
	}
	if len(remappedTables.ExplorationAnchors) > 0 {
		if _, err := d.db.Core.NewInsert().Conn(tx).Model(&remappedTables.ExplorationAnchors).ModelTableExpr("exploration_anchors").Exec(context.Background()); err != nil {
			return nil, fmt.Errorf("restore exploration_anchors: %w", err)
		}
	}
	if len(remappedTables.TaskConstraints) > 0 {
		if _, err := d.db.Core.NewInsert().Conn(tx).Model(&remappedTables.TaskConstraints).ModelTableExpr("task_constraints").Exec(context.Background()); err != nil {
			return nil, fmt.Errorf("restore task_constraints: %w", err)
		}
	}
	if len(remappedTables.Activity) > 0 {
		if _, err := d.db.Core.NewInsert().Conn(tx).Model(&remappedTables.Activity).ModelTableExpr("activity").Exec(context.Background()); err != nil {
			return nil, fmt.Errorf("restore activity: %w", err)
		}
	}
	if warning, err := d.restoreTaskRelations(tx, taskID, remappedTables.TaskRelations); err != nil {
		return nil, err
	} else {
		warnings = append(warnings, warning...)
	}
	if err := d.restoreArchiveSideQuestions(tx, remappedTables.SideQuestionSessions, remappedTables.SideQuestionRequests); err != nil {
		return nil, err
	}
	if warning, err := d.restoreTaskScopes(tx, remappedTables.TaskScope); err != nil {
		return nil, err
	} else {
		warnings = append(warnings, warning...)
	}
	if warning, err := d.restoreTaskLLMProfiles(tx, remappedTables.TaskLLMProfiles); err != nil {
		return nil, err
	} else {
		warnings = append(warnings, warning...)
	}
	if len(remappedTables.TaskAssetLinks) > 0 {
		if _, err := d.db.Core.NewInsert().Conn(tx).Model(&remappedTables.TaskAssetLinks).ModelTableExpr("task_asset_links").Exec(context.Background()); err != nil {
			return nil, fmt.Errorf("restore task_asset_links: %w", err)
		}
	}
	if len(remappedTables.Findings) > 0 {
		if _, err := d.db.Core.NewInsert().Conn(tx).Model(&remappedTables.Findings).ModelTableExpr("findings").Exec(context.Background()); err != nil {
			return nil, fmt.Errorf("restore findings: %w", err)
		}
	}
	if err := d.restoreFindingTrafficTx(tx, snapshot); err != nil {
		return nil, fmt.Errorf("restore finding traffic: %w", err)
	}
	if err := d.restoreArchiveLLMRecords(tx, snapshot, llmRecords); err != nil {
		return nil, err
	}
	if len(remappedTables.LLMUsage) > 0 {
		if _, err := d.db.Core.NewInsert().Conn(tx).Model(&remappedTables.LLMUsage).ModelTableExpr("llm_usage").Exec(context.Background()); err != nil {
			return nil, fmt.Errorf("restore llm_usage: %w", err)
		}
	}
	if len(remappedTables.SkillUsage) > 0 {
		if _, err := d.db.Core.NewInsert().Conn(tx).Model(&remappedTables.SkillUsage).ModelTableExpr("skill_usage").Exec(context.Background()); err != nil {
			return nil, fmt.Errorf("restore skill_usage: %w", err)
		}
	}
	if len(remappedTables.ToolUsage) > 0 {
		if _, err := d.db.Core.NewInsert().Conn(tx).Model(&remappedTables.ToolUsage).ModelTableExpr("tool_usage").Exec(context.Background()); err != nil {
			return nil, fmt.Errorf("restore tool_usage: %w", err)
		}
	}
	if err := d.restoreInterceptRows(tx, remappedTables.InterceptPending); err != nil {
		return nil, err
	}
	warningsRaw, _ := json.Marshal(warnings)
	if _, err := tx.Exec(`UPDATE task_archives SET warnings=$2,phase='database_restored',progress=85,error='' WHERE id=$1`, archiveID, string(warningsRaw)); err != nil {
		return nil, err
	}
	return warnings, tx.Commit()
}

// Older manifests predate side-question memory and context columns.
func (d *taskArchiveStoreImpl) restoreArchiveSideQuestions(tx *sql.Tx, sessions []dto.TaskArchiveSideQuestionSession, requests []dto.TaskArchiveSideQuestionRequest) error {
	sessions = slices.Clone(sessions)
	for i := range sessions {
		row := &sessions[i]
		if len(row.Memory) == 0 || string(row.Memory) == "null" {
			row.Memory = json.RawMessage(`{}`)
		}
	}
	requests = slices.Clone(requests)
	for i := range requests {
		row := &requests[i]
		if len(row.ContextInfo) == 0 || string(row.ContextInfo) == "null" {
			row.ContextInfo = json.RawMessage(`{}`)
		}
	}
	if len(sessions) > 0 {
		if _, err := d.db.Core.NewInsert().Conn(tx).Model(&sessions).ModelTableExpr("side_question_sessions").Exec(context.Background()); err != nil {
			return fmt.Errorf("restore side_question_sessions: %w", err)
		}
	}
	if len(requests) > 0 {
		if _, err := d.db.Core.NewInsert().Conn(tx).Model(&requests).ModelTableExpr("side_question_requests").Exec(context.Background()); err != nil {
			return fmt.Errorf("restore side_question_requests: %w", err)
		}
	}
	return nil
}

func (d *taskArchiveStoreImpl) restoreArchiveLLMRecords(tx *sql.Tx, snapshot *dto.TaskArchiveSnapshot, llmRecords io.Reader) error {
	if snapshot.StreamedTables.LLMRecords != nil {
		count, err := d.restoreStreamedArchiveLLMRecords(tx, llmRecords)
		if err != nil {
			return fmt.Errorf("restore llm_records: %w", err)
		}
		if expected := snapshot.DataCounts.LLMRecords; count != expected {
			return fmt.Errorf("restore llm_records: row count %d does not match manifest %d", count, expected)
		}
	} else if len(snapshot.Tables.LLMRecords) > 0 {
		if _, err := d.db.Core.NewInsert().Conn(tx).Model(&snapshot.Tables.LLMRecords).ModelTableExpr("llm_records").Exec(context.Background()); err != nil {
			return fmt.Errorf("restore llm_records: %w", err)
		}
	}
	return nil
}

func (d *taskArchiveStoreImpl) restoreArchivedTask(tx *sql.Tx, snapshot *dto.TaskArchiveSnapshot, taskID, expID, remainingTimeoutSeconds int64) ([]string, error) {
	if len(snapshot.Tables.Tasks) != 1 || snapshot.Tables.Tasks[0].ID != taskID {
		return nil, errors.New("restore task row: expected one matching row")
	}
	row := snapshot.Tables.Tasks[0]
	warnings := []string{}
	for _, ref := range []struct {
		id             **int64
		table, warning string
	}{
		{&row.CategoryID, "task_categories", "任务分类 %d 已删除，已恢复为未分类"},
		{&row.CompanyID, "companies", "任务企业 %d 已删除，企业关联已跳过"},
		{&row.LLMProfileID, "llm_profiles", "LLM 配置 %d 已删除，已从任务配置中移除"},
		{&row.ActiveLLMProfileID, "llm_profiles", "LLM 配置 %d 已删除，已从任务配置中移除"},
	} {
		if *ref.id == nil || **ref.id <= 0 {
			continue
		}
		id := **ref.id
		exists, err := d.rowExists(tx, ref.table, id)
		if err != nil {
			return nil, err
		}
		if !exists {
			*ref.id = nil
			warnings = append(warnings, fmt.Sprintf(ref.warning, id))
		}
	}
	if err := d.restoreExplorationStub(tx, snapshot.Tables.Explorations, expID); err != nil {
		return nil, err
	}
	if err := d.restoreTaskStub(tx, row, taskID, remainingTimeoutSeconds); err != nil {
		return nil, err
	}
	return warnings, nil
}

func (d *taskArchiveStoreImpl) restoreExplorationStub(tx *sql.Tx, rows []dto.TaskArchiveExploration, expID int64) error {
	if len(rows) != 1 || rows[0].ID != expID {
		return errors.New("restore exploration: expected one matching row")
	}
	row := rows[0]
	_, err := tx.Exec(`UPDATE explorations SET description=$2,goal=$3,status=$4,created_at=$5,updated_at=$6,round_no=$7 WHERE id=$1`,
		expID, row.Description, row.Goal, row.Status, row.CreatedAt, row.UpdatedAt, row.RoundNo)
	return err
}

func (d *taskArchiveStoreImpl) restoreTaskStub(tx *sql.Tx, row dto.TaskArchiveTask, taskID, remaining int64) error {
	_, err := tx.Exec(`UPDATE tasks SET
 name=$2,category_id=$3,description=$4,goal=$5,status=$6,paused=$7,
 queued=false,queued_at=NULL,queue_mode='',llm_profile_id=$8,active_llm_profile_id=$9,
 llm_chain_revision=$10,company_id=$11,parent_ref=$12,timeout_seconds=$13,
 plan_heartbeat_seconds=$14,coverage_enabled=$15,pinned_at=$16,first_run_at=$17,
 deadline_at=CASE WHEN $7 AND $22>0 THEN now()+make_interval(secs=>$22::double precision) ELSE $18::timestamptz END,
 deleted_at=NULL,archived_at=NULL,completed_at=$19,created_at=$20,updated_at=$21 WHERE id=$1`,
		taskID, row.Name, row.CategoryID, row.Description, row.Goal, row.Status, row.Paused,
		row.LLMProfileID, row.ActiveLLMProfileID, row.LLMChainRevision, row.CompanyID, row.ParentRef,
		row.TimeoutSeconds, row.PlanHeartbeatSeconds, row.CoverageEnabled, row.PinnedAt, row.FirstRunAt,
		row.DeadlineAt, row.CompletedAt, row.CreatedAt, row.UpdatedAt, remaining)
	return err
}

func (d *taskArchiveStoreImpl) rowExists(tx *sql.Tx, table string, id int64) (bool, error) {
	switch table {
	case "task_categories", "llm_profiles", "companies", "tasks", "assets":
	default:
		return false, fmt.Errorf("archive reference table %q is not allowed", table)
	}
	if id <= 0 {
		return false, nil
	}
	var exists bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM `+table+` WHERE id=$1)`, id).Scan(&exists)
	return exists, err
}

func (d *taskArchiveStoreImpl) restoreStreamedArchiveLLMRecords(tx *sql.Tx, reader io.Reader) (int64, error) {
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	var count int64
	for {
		var row *dto.TaskArchiveLLMRecord
		if err := decoder.Decode(&row); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return 0, err
		}
		if row == nil {
			return 0, errors.New("streamed archive row must be a JSON object")
		}
		if _, err := d.db.Core.NewInsert().Conn(tx).Model(row).ModelTableExpr("llm_records").Exec(context.Background()); err != nil {
			return 0, err
		}
		count++
	}
	return count, nil
}

func (d *taskArchiveStoreImpl) restoreArchiveAssets(tx *sql.Tx, taskID int64, rows []dto.TaskArchiveAsset) (map[int64]int64, []string, error) {
	mapping := make(map[int64]int64, len(rows))
	warnings := []string{}
	for _, row := range rows {
		oldID := row.ID
		if oldID <= 0 {
			return nil, nil, errors.New("archived asset has invalid id")
		}
		if companyID := archiveValue(row.CompanyID); companyID > 0 {
			exists, err := d.rowExists(tx, "companies", companyID)
			if err != nil {
				return nil, nil, err
			}
			if !exists {
				row.CompanyID = nil
				row.CompanySource = "explicit"
				warnings = append(warnings, fmt.Sprintf("资产 %d 的企业 %d 已删除，已恢复为未归属", oldID, companyID))
			}
		}
		if existing, found, err := d.findArchiveAssetNaturalID(tx, row); err != nil {
			return nil, nil, err
		} else if found {
			mapping[oldID] = existing
			if _, err := tx.Exec(`UPDATE assets SET task_ids=CASE WHEN $1=ANY(task_ids) THEN task_ids ELSE array_append(task_ids,$1) END WHERE id=$2`, taskID, existing); err != nil {
				return nil, nil, err
			}
			continue
		}
		candidate := oldID
		occupied, err := d.rowExists(tx, "assets", oldID)
		if err != nil {
			return nil, nil, err
		}
		if occupied {
			if err := tx.QueryRow(`SELECT nextval(pg_get_serial_sequence('assets','id'))`).Scan(&candidate); err != nil {
				return nil, nil, err
			}
			row.ID = candidate
			warnings = append(warnings, fmt.Sprintf("资产 ID %d 已被占用，恢复为 %d", oldID, candidate))
		}
		row.TaskIDs = mergeArchiveTaskIDs(row.TaskIDs, taskID)
		res, err := d.db.Core.NewInsert().Conn(tx).Model(&row).ModelTableExpr("assets").
			Value("open_ports", "?::jsonb[]", archiveJSONArray(row.OpenPorts)).
			Value("auth", "?::jsonb[]", archiveJSONArray(row.Auth)).
			Value("params", "?::jsonb[]", archiveJSONArray(row.Params)).
			On("CONFLICT DO NOTHING").Exec(context.Background())
		if err != nil {
			return nil, nil, err
		}
		inserted, _ := res.RowsAffected()
		if inserted == 0 {
			existing, found, findErr := d.findArchiveAssetNaturalID(tx, row)
			if findErr != nil || !found {
				return nil, nil, errors.Join(findErr, fmt.Errorf("could not restore asset %d", oldID))
			}
			candidate = existing
			if _, err := tx.Exec(`UPDATE assets SET task_ids=CASE WHEN $1=ANY(task_ids) THEN task_ids ELSE array_append(task_ids,$1) END WHERE id=$2`, taskID, existing); err != nil {
				return nil, nil, err
			}
		}
		mapping[oldID] = candidate
	}
	return mapping, warnings, nil
}

// Bun treats []RawMessage as byte arrays inside PostgreSQL arrays. Bind JSON
// text elements explicitly so jsonb[] retains the original JSON values.
func archiveJSONArray(values []json.RawMessage) any {
	if values == nil {
		return pgdialect.Array([]string(nil))
	}
	texts := make([]string, len(values))
	for i, value := range values {
		if value == nil {
			texts[i] = "null"
		} else {
			texts[i] = string(value)
		}
	}
	return pgdialect.Array(texts)
}

func mergeArchiveTaskIDs(values []int64, taskID int64) []int64 {
	out := []int64{}
	seen := map[int64]bool{}
	for _, id := range values {
		if id > 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	if !seen[taskID] {
		out = append(out, taskID)
	}
	return out
}

func archiveValue[T any](value *T) T {
	if value != nil {
		return *value
	}
	var zero T
	return zero
}

func (d *taskArchiveStoreImpl) findArchiveAssetNaturalID(tx *sql.Tx, row dto.TaskArchiveAsset) (int64, bool, error) {
	typeName := row.Type
	var query string
	var args []any
	switch typeName {
	case "root_domain":
		query, args = `SELECT id FROM assets WHERE type='root_domain' AND domain=$1`, []any{archiveValue(row.Domain)}
	case "ip":
		query, args = `SELECT id FROM assets WHERE type='ip' AND ip=$1`, []any{archiveValue(row.IP)}
	case "subdomain":
		query, args = `SELECT id FROM assets WHERE type='subdomain' AND domain=$1 AND COALESCE(record_type,'')=$2`, []any{archiveValue(row.Domain), archiveValue(row.RecordType)}
	case "app":
		if bundle := archiveValue(row.BundleID); bundle != "" {
			query, args = `SELECT id FROM assets WHERE type='app' AND bundle_id=$1`, []any{bundle}
		} else {
			query, args = `SELECT id FROM assets WHERE type='app' AND bundle_id IS NULL AND app_name=$1`, []any{archiveValue(row.AppName)}
		}
	case "service":
		if archiveValue(row.ServiceType) == "http" {
			query, args = `SELECT id FROM assets WHERE type='service' AND service_type='http' AND url=$1`, []any{archiveValue(row.URL)}
		} else {
			port := archiveValue(row.Port)
			query, args = `SELECT id FROM assets WHERE type='service' AND service_type='other' AND COALESCE(domain,'')=$1 AND COALESCE(ip,'')=$2 AND port=$3 AND service_name=$4`, []any{archiveValue(row.Domain), archiveValue(row.IP), port, archiveValue(row.ServiceName)}
		}
	case "endpoint":
		query, args = `SELECT id FROM assets WHERE type='endpoint' AND url=$1 AND method=$2`, []any{archiveValue(row.URL), archiveValue(row.Method)}
	default:
		return 0, false, fmt.Errorf("unsupported archived asset type %q", typeName)
	}
	var id int64
	err := tx.QueryRow(query, args...).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return id, err == nil, err
}

func remapArchiveAssetReferences(tables dto.TaskArchiveTables, mapping map[int64]int64) (dto.TaskArchiveTables, error) {
	out := tables
	remap := func(id int64) int64 {
		if next, ok := mapping[id]; ok {
			return next
		}
		return id
	}
	out.ExplorationAnchors = slices.Clone(tables.ExplorationAnchors)
	for i := range out.ExplorationAnchors {
		row := &out.ExplorationAnchors[i]
		row.AssetID = remap(row.AssetID)
	}
	out.TaskAssetLinks = slices.Clone(tables.TaskAssetLinks)
	for i := range out.TaskAssetLinks {
		row := &out.TaskAssetLinks[i]
		row.AssetID = remap(row.AssetID)
	}
	out.Findings = slices.Clone(tables.Findings)
	for i := range out.Findings {
		row := &out.Findings[i]
		row.AssetIDs = slices.Clone(row.AssetIDs)
		for j, id := range row.AssetIDs {
			row.AssetIDs[j] = remap(id)
		}
	}
	out.ExplorationNodes = slices.Clone(tables.ExplorationNodes)
	for i := range out.ExplorationNodes {
		row := &out.ExplorationNodes[i]
		if len(row.Payload) == 0 {
			continue
		}
		var payload map[string]json.RawMessage
		if err := json.Unmarshal(row.Payload, &payload); err != nil {
			return dto.TaskArchiveTables{}, err
		}
		if raw, ok := payload["asset_ids"]; ok {
			var ids []int64
			if err := json.Unmarshal(raw, &ids); err != nil {
				return dto.TaskArchiveTables{}, err
			}
			for j, id := range ids {
				ids[j] = remap(id)
			}
			payload["asset_ids"], _ = json.Marshal(ids)
			var err error
			row.Payload, err = json.Marshal(payload)
			if err != nil {
				return dto.TaskArchiveTables{}, err
			}
		}
	}
	return out, nil
}

func (d *taskArchiveStoreImpl) restoreTaskRelations(tx *sql.Tx, taskID int64, rows []dto.TaskArchiveTaskRelation) ([]string, error) {
	warnings := []string{}
	for _, row := range rows {
		exists, err := d.liveTaskExists(tx, row.SourceTaskID)
		if err != nil {
			return nil, err
		}
		if !exists {
			warnings = append(warnings, fmt.Sprintf("来源任务 %d 不可用，继承关系已跳过", row.SourceTaskID))
			continue
		}
		if _, err := tx.Exec(`INSERT INTO task_relations(task_id,source_task_id,created_at) VALUES($1,$2,COALESCE($3::timestamptz,now())) ON CONFLICT DO NOTHING`, taskID, row.SourceTaskID, archiveTime(row.CreatedAt)); err != nil {
			return nil, err
		}
	}
	return warnings, nil
}

func (d *taskArchiveStoreImpl) restoreTaskScopes(tx *sql.Tx, rows []dto.TaskArchiveTaskScope) ([]string, error) {
	warnings := []string{}
	for _, row := range rows {
		if companyID := archiveValue(row.CompanyID); companyID > 0 {
			exists, err := d.rowExists(tx, "companies", companyID)
			if err != nil {
				return nil, err
			}
			if !exists {
				warnings = append(warnings, fmt.Sprintf("企业 %d 已删除，关联范围已跳过", companyID))
				continue
			}
		}
		if _, err := tx.Exec(`INSERT INTO task_scope(id,task_id,kind,company_id,domain,net,value,source,reason,created_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) ON CONFLICT DO NOTHING`,
			row.ID, row.TaskID, row.Kind, row.CompanyID, row.Domain, row.Net, row.Value, row.Source, row.Reason, row.CreatedAt); err != nil {
			return nil, err
		}
	}
	return warnings, nil
}

func (d *taskArchiveStoreImpl) restoreTaskLLMProfiles(tx *sql.Tx, rows []dto.TaskArchiveTaskLLMProfile) ([]string, error) {
	warnings := []string{}
	position := 0
	for _, row := range rows {
		exists, err := d.rowExists(tx, "llm_profiles", row.ProfileID)
		if err != nil {
			return nil, err
		}
		if !exists {
			warnings = append(warnings, fmt.Sprintf("LLM 配置 %d 已删除，配置链项已跳过", row.ProfileID))
			continue
		}
		if _, err := tx.Exec(`INSERT INTO task_llm_profiles(task_id,profile_id,position,status,last_error,exhausted_at,created_at,updated_at)
 VALUES($1,$2,$3,$4,$5,$6,COALESCE($7::timestamptz,now()),COALESCE($8::timestamptz,now())) ON CONFLICT DO NOTHING`,
			row.TaskID, row.ProfileID, position, row.Status, row.LastError, row.ExhaustedAt, archiveTime(row.CreatedAt), archiveTime(row.UpdatedAt)); err != nil {
			return nil, err
		}
		position++
	}
	return warnings, nil
}

func (d *taskArchiveStoreImpl) restoreInterceptRows(tx *sql.Tx, rows []dto.TaskArchiveInterceptPending) error {
	for _, row := range rows {
		if row.DecisionSource == "" {
			row.DecisionSource = "unknown"
			if row.RuleID != nil {
				row.DecisionSource = "rule"
			} else if strings.HasPrefix(row.Reason, "[模型]") {
				row.DecisionSource = "model"
			}
		}
		var audit map[string]json.RawMessage
		if string(row.Audit) == "null" {
			row.Audit = nil
		}
		if len(row.Audit) > 0 {
			if err := json.Unmarshal(row.Audit, &audit); err != nil {
				return err
			}
		}
		if row.Status == "pending" {
			row.Status = "timeout"
			row.Reason = "任务归档期间审批已超时"
			now := time.Now().UTC()
			row.DecidedAt = &now
			if audit != nil {
				audit["effective_action"] = json.RawMessage(`"deny"`)
				audit["decision_reason"], _ = json.Marshal(row.Reason)
				audit["execution_status"] = json.RawMessage(`"not_executed"`)
			}
		} else if string(audit["execution_status"]) == `"awaiting_result"` {
			audit["execution_status"] = json.RawMessage(`"unknown"`)
		}
		if audit != nil {
			var err error
			row.Audit, err = json.Marshal(audit)
			if err != nil {
				return err
			}
		}
		if _, err := d.db.Core.NewInsert().Conn(tx).Model(&row).ModelTableExpr("intercept_pending").Exec(context.Background()); err != nil {
			return err
		}
	}
	return nil
}

func archiveTime(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	return &value
}

func (d *taskArchiveStoreImpl) liveTaskExists(tx *sql.Tx, id int64) (bool, error) {
	if id <= 0 {
		return false, nil
	}
	var exists bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM tasks WHERE id=$1 AND deleted_at IS NULL)`, id).Scan(&exists)
	return exists, err
}

// CompleteTaskArchiveRestore removes compact metadata after every external
// component has been verified and the package has been consumed.
func (d *taskArchiveStoreImpl) CompleteTaskArchiveRestore(archiveID int64) error {
	if err := d.initialized(); err != nil {
		return err
	}
	res, err := d.db.Exec(`DELETE FROM task_archives archive USING tasks task
WHERE archive.id=$1 AND archive.task_id=task.id AND task.deleted_at IS NULL AND task.archived_at IS NULL`, archiveID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return ErrTaskArchiveState
	}
	return nil
}

// DeleteTaskArchiveStub permanently removes the cold task after its package has
// been staged for deletion. Dependency protection is rechecked transactionally.
func (d *taskArchiveStoreImpl) DeleteTaskArchiveStub(archiveID int64) error {
	if err := d.initialized(); err != nil {
		return err
	}
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	if err := coordinateWithSchemaMigration(tx); err != nil {
		return err
	}
	taskID, expID, err := d.lockTaskArchive(tx, archiveID, Deleting)
	if err != nil {
		return err
	}
	var dependent int64
	err = tx.QueryRow(`SELECT task_id FROM task_archives WHERE id<>$1 AND $2=ANY(source_task_ids) LIMIT 1`, archiveID, taskID).Scan(&dependent)
	if err == nil {
		return fmt.Errorf("%w: task %d", ErrTaskArchiveDeleteBlocked, dependent)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM tasks WHERE id=$1 AND archived_at IS NOT NULL`, taskID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM explorations WHERE id=$1`, expID); err != nil {
		return err
	}
	return tx.Commit()
}
