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
	"github.com/uptrace/bun"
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
	return d.withLockedArchive(archiveID, Archiving, func(ctx context.Context, tx bun.Tx, taskID, expID int64) error {
		if taskID != snapshot.TaskID || expID != snapshot.ExplorationID {
			return fmt.Errorf("%w: archive snapshot identity/state mismatch", ErrTaskArchiveState)
		}
		// Unlike queueing, compaction must wait for every live dependent to finish archiving.
		blockers := liveArchiveDependents(tx).Column("child.id").Where("relation.source_task_id = ?", taskID)
		if err := checkArchiveDependency(ctx, blockers, ErrTaskArchiveDependent); err != nil {
			return err
		}
		if err := postgresTextError(archivePath, sha256); err != nil {
			return err
		}
		if err := compactTaskArchiveData(ctx, tx, taskID, expID, snapshot.ExclusiveAssetIDs); err != nil {
			return err
		}
		_, err := tx.NewUpdate().Table("task_archives").
			Set("state = ?", ArchiveReady).Set("phase = 'ready'").Set("progress = 100").Set("error = ''").
			Set("archive_path = ?", archivePath).Set("sha256 = ?", sha256).
			Set("original_size = ?", originalSize).Set("compressed_size = ?", compressedSize).
			Set("data_counts = ?", string(countsRaw)).Set("aggregate_stats = ?", string(statsRaw)).
			Set("format_version = ?", snapshot.FormatVersion).Set("archived_at = now()").Set("warnings = '[]'").
			Where("id = ?", archiveID).Exec(ctx)
		return err
	})
}

func (d *taskArchiveStoreImpl) withLockedArchive(archiveID int64, expectedState string,
	fn func(ctx context.Context, tx bun.Tx, taskID, expID int64) error,
) error {
	core, err := d.core()
	if err != nil {
		return err
	}
	return core.RunInTx(context.Background(), nil, func(ctx context.Context, tx bun.Tx) error {
		if err := coordinateWithSchemaMigration(ctx, tx); err != nil {
			return err
		}
		var taskID, expID int64
		var state string
		err := tx.NewSelect().TableExpr("task_archives AS archive").
			Column("archive.task_id", "task.exploration_id", "archive.state").
			Join("JOIN tasks AS task ON task.id = archive.task_id").
			Where("archive.id = ?", archiveID).For("UPDATE OF archive, task").Scan(ctx, &taskID, &expID, &state)
		if err != nil {
			return err
		}
		if state != expectedState {
			return fmt.Errorf("%w: expected %s, got %s", ErrTaskArchiveState, expectedState, state)
		}
		return fn(ctx, tx, taskID, expID)
	})
}

func compactTaskArchiveData(ctx context.Context, tx bun.Tx, taskID, expID int64, exclusiveAssetIDs []int64) error {
	// Prevent task/asset ownership from changing while exclusivity is rechecked.
	if _, err := tx.ExecContext(ctx, "LOCK TABLE assets, exploration_anchors IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return err
	}
	taskKey := strconv.FormatInt(taskID, 10)
	for _, query := range []*bun.DeleteQuery{
		tx.NewDelete().Table("intercept_pending").Where("COALESCE(task_id, '') = ?", taskKey),
		deleteLLMRecordsForTask(tx.NewDelete(), taskKey),
		tx.NewDelete().Table("llm_usage").Where("COALESCE(task_id, '') = ? OR exploration_id = ?", taskKey, expID),
		tx.NewDelete().Table("skill_usage").Where("task_id = ? OR exploration_id = ?", taskID, expID),
		tx.NewDelete().Table("tool_usage").Where("task_id = ? OR exploration_id = ?", taskID, expID),
		tx.NewDelete().Table("side_question_sessions").Where("task_id = ?", taskID),
		tx.NewDelete().Table("findings").Where("task_id = ?", taskID),
		tx.NewDelete().Table("task_relations").Where("task_id = ? OR source_task_id = ?", taskID, taskID),
		tx.NewDelete().Table("task_asset_links").Where("task_id = ?", taskID),
		tx.NewDelete().Table("task_llm_profiles").Where("task_id = ?", taskID),
		tx.NewDelete().Table("task_scope").Where("task_id = ?", taskID),
		tx.NewDelete().Table("task_constraints").Where("exploration_id = ?", expID),
		tx.NewDelete().Table("activity").Where("exploration_id = ?", expID),
		tx.NewDelete().Table("exploration_nodes").Where("exploration_id = ?", expID),
	} {
		if _, err := query.Exec(ctx); err != nil {
			return err
		}
	}
	if _, err := tx.NewUpdate().Table("assets").Set("task_ids = array_remove(task_ids, ?::bigint)", taskID).
		Where("? = ANY(task_ids)", taskID).Exec(ctx); err != nil {
		return err
	}
	if len(exclusiveAssetIDs) > 0 {
		if _, err := tx.NewDelete().TableExpr("assets AS asset").
			Where("asset.id = ANY(?::bigint[])", pgdialect.Array(exclusiveAssetIDs)).
			ApplyQueryBuilder(exclusiveArchiveAssets(tx, taskID)).Exec(ctx); err != nil {
			return err
		}
	}
	if _, err := tx.NewUpdate().Table("explorations").Set("description = ''").Set("goal = ''").Set("status = 'open'").
		Where("id = ?", expID).Exec(ctx); err != nil {
		return err
	}
	_, err := tx.NewUpdate().Table("tasks").
		Set("name = ''").Set("category_id = NULL").Set("description = ''").Set("goal = ''").
		Set("paused = true").Set("queued = false").Set("queued_at = NULL").Set("queue_mode = ''").
		Set("llm_profile_id = NULL").Set("active_llm_profile_id = NULL").Set("llm_chain_revision = llm_chain_revision + 1").
		Set("company_id = NULL").Set("parent_ref = NULL").Set("timeout_seconds = 0").Set("coverage_enabled = true").
		Set("pinned_at = NULL").Set("first_run_at = NULL").Set("deadline_at = NULL").
		Set("archived_at = now()").Set("deleted_at = now()").Where("id = ?", taskID).Exec(ctx)
	return err
}

// RestoreTaskArchive restores PostgreSQL rows from a verified manifest. It is
// idempotent for accounting/traffic retry scenarios and returns non-fatal
// warnings for global objects that intentionally are not recreated.
func (d *taskArchiveStoreImpl) RestoreTaskArchive(archiveID int64, snapshot *dto.TaskArchiveSnapshot, remainingTimeoutSeconds int64) ([]string, error) {
	return d.restoreTaskArchive(archiveID, snapshot, remainingTimeoutSeconds, nil)
}

// RestoreTaskArchiveWithLLMRecords restores a v2 or newer package whose heavyweight LLM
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
	var warnings []string
	err := d.withLockedArchive(archiveID, Restoring, func(ctx context.Context, tx bun.Tx, taskID, expID int64) error {
		if taskID != snapshot.TaskID || expID != snapshot.ExplorationID {
			return fmt.Errorf("%w: restore snapshot identity/state mismatch", ErrTaskArchiveState)
		}
		var err error
		warnings, err = restoreTaskArchiveRows(ctx, tx, archiveID, snapshot, remainingTimeoutSeconds, llmRecords)
		return err
	})
	return warnings, err
}

func restoreTaskArchiveRows(ctx context.Context, tx bun.Tx, archiveID int64, snapshot *dto.TaskArchiveSnapshot,
	remainingTimeoutSeconds int64, llmRecords io.Reader,
) ([]string, error) {
	taskID, expID := snapshot.TaskID, snapshot.ExplorationID
	warnings := []string{}
	assetMap, assetWarnings, err := restoreArchiveAssets(ctx, tx, taskID, snapshot.Tables.Assets)
	if err != nil {
		return nil, err
	}
	warnings = append(warnings, assetWarnings...)

	taskWarnings, err := restoreArchivedTask(ctx, tx, snapshot, taskID, expID, remainingTimeoutSeconds)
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
	if err := insertArchiveRows(ctx, tx, "exploration_nodes", remappedTables.ExplorationNodes); err != nil {
		return nil, err
	}
	if err := insertArchiveRows(ctx, tx, "exploration_edges", remappedTables.ExplorationEdges); err != nil {
		return nil, err
	}
	if err := insertArchiveRows(ctx, tx, "exploration_anchors", remappedTables.ExplorationAnchors); err != nil {
		return nil, err
	}
	if err := insertArchiveRows(ctx, tx, "task_constraints", remappedTables.TaskConstraints); err != nil {
		return nil, err
	}
	if err := insertArchiveRows(ctx, tx, "activity", remappedTables.Activity); err != nil {
		return nil, err
	}
	if warning, err := restoreTaskRelations(ctx, tx, taskID, remappedTables.TaskRelations); err != nil {
		return nil, err
	} else {
		warnings = append(warnings, warning...)
	}
	if err := restoreArchiveSideQuestions(ctx, tx, remappedTables.SideQuestionSessions, remappedTables.SideQuestionRequests); err != nil {
		return nil, err
	}
	if warning, err := restoreTaskScopes(ctx, tx, remappedTables.TaskScope); err != nil {
		return nil, err
	} else {
		warnings = append(warnings, warning...)
	}
	if warning, err := restoreTaskLLMProfiles(ctx, tx, remappedTables.TaskLLMProfiles); err != nil {
		return nil, err
	} else {
		warnings = append(warnings, warning...)
	}
	if err := insertArchiveRows(ctx, tx, "task_asset_links", remappedTables.TaskAssetLinks); err != nil {
		return nil, err
	}
	if err := insertArchiveRows(ctx, tx, "findings", remappedTables.Findings); err != nil {
		return nil, err
	}
	if err := restoreFindingTrafficTx(ctx, tx, snapshot); err != nil {
		return nil, fmt.Errorf("restore finding traffic: %w", err)
	}
	if err := restoreArchiveLLMRecords(ctx, tx, snapshot, llmRecords); err != nil {
		return nil, err
	}
	if err := insertArchiveRows(ctx, tx, "llm_usage", remappedTables.LLMUsage); err != nil {
		return nil, err
	}
	if err := insertArchiveRows(ctx, tx, "skill_usage", remappedTables.SkillUsage); err != nil {
		return nil, err
	}
	if err := insertArchiveRows(ctx, tx, "tool_usage", remappedTables.ToolUsage); err != nil {
		return nil, err
	}
	if err := restoreInterceptRows(ctx, tx, remappedTables.InterceptPending); err != nil {
		return nil, err
	}
	warningsRaw, err := json.Marshal(warnings)
	if err != nil {
		return nil, err
	}
	if _, err := tx.NewUpdate().Table("task_archives").Set("warnings = ?", string(warningsRaw)).
		Set("phase = 'database_restored'").Set("progress = 85").Set("error = ''").Where("id = ?", archiveID).Exec(ctx); err != nil {
		return nil, err
	}
	return warnings, nil
}

func insertArchiveRows[T any](ctx context.Context, tx bun.Tx, table string, rows []T) error {
	if len(rows) == 0 {
		return nil
	}
	if _, err := tx.NewInsert().Model(&rows).ModelTableExpr("?", bun.Ident(table)).Exec(ctx); err != nil {
		return fmt.Errorf("restore %s: %w", table, err)
	}
	return nil
}

// Older manifests predate side-question memory and context columns.
func restoreArchiveSideQuestions(ctx context.Context, tx bun.Tx, sessions []dto.TaskArchiveSideQuestionSession, requests []dto.TaskArchiveSideQuestionRequest) error {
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
	if err := insertArchiveRows(ctx, tx, "side_question_sessions", sessions); err != nil {
		return err
	}
	return insertArchiveRows(ctx, tx, "side_question_requests", requests)
}

func restoreArchiveLLMRecords(ctx context.Context, tx bun.Tx, snapshot *dto.TaskArchiveSnapshot, llmRecords io.Reader) error {
	if snapshot.StreamedTables.LLMRecords != nil {
		count, err := restoreStreamedArchiveLLMRecords(ctx, tx, llmRecords)
		if err != nil {
			return fmt.Errorf("restore llm_records: %w", err)
		}
		if expected := snapshot.DataCounts.LLMRecords; count != expected {
			return fmt.Errorf("restore llm_records: row count %d does not match manifest %d", count, expected)
		}
		return nil
	}
	return insertArchiveRows(ctx, tx, "llm_records", snapshot.Tables.LLMRecords)
}

func restoreArchivedTask(ctx context.Context, tx bun.Tx, snapshot *dto.TaskArchiveSnapshot, taskID, expID, remainingTimeoutSeconds int64) ([]string, error) {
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
		exists, err := archiveReferenceExists(ctx, tx, ref.table, id)
		if err != nil {
			return nil, err
		}
		if !exists {
			*ref.id = nil
			warnings = append(warnings, fmt.Sprintf(ref.warning, id))
		}
	}
	if err := restoreExplorationStub(ctx, tx, snapshot.Tables.Explorations, expID); err != nil {
		return nil, err
	}
	if err := restoreTaskStub(ctx, tx, row, taskID, remainingTimeoutSeconds); err != nil {
		return nil, err
	}
	return warnings, nil
}

func restoreExplorationStub(ctx context.Context, tx bun.Tx, rows []dto.TaskArchiveExploration, expID int64) error {
	if len(rows) != 1 || rows[0].ID != expID {
		return errors.New("restore exploration: expected one matching row")
	}
	row := rows[0]
	if err := postgresTextError(archiveValue(row.Description), row.Goal, row.Status); err != nil {
		return err
	}
	_, err := tx.NewUpdate().Table("explorations").
		Set("description = ?", row.Description).Set("goal = ?", row.Goal).Set("status = ?", row.Status).
		Set("created_at = ?", row.CreatedAt).Set("updated_at = ?", row.UpdatedAt).Set("round_no = ?", row.RoundNo).
		Where("id = ?", expID).Exec(ctx)
	return err
}

func restoreTaskStub(ctx context.Context, tx bun.Tx, row dto.TaskArchiveTask, taskID, remaining int64) error {
	if err := postgresTextError(row.Name, row.Description, row.Goal, row.Status, archiveValue(row.ParentRef)); err != nil {
		return err
	}
	q := tx.NewUpdate().Table("tasks").
		Set("name = ?", row.Name).Set("category_id = ?", row.CategoryID).
		Set("description = ?", row.Description).Set("goal = ?", row.Goal).Set("status = ?", row.Status).Set("paused = ?", row.Paused).
		Set("queued = false").Set("queued_at = NULL").Set("queue_mode = ''").
		Set("llm_profile_id = ?", row.LLMProfileID).Set("active_llm_profile_id = ?", row.ActiveLLMProfileID).
		Set("llm_chain_revision = ?", row.LLMChainRevision).Set("company_id = ?", row.CompanyID).Set("parent_ref = ?", row.ParentRef).
		Set("timeout_seconds = ?", row.TimeoutSeconds).Set("plan_heartbeat_seconds = ?", row.PlanHeartbeatSeconds).
		Set("coverage_enabled = ?", row.CoverageEnabled).Set("pinned_at = ?", row.PinnedAt).Set("first_run_at = ?", row.FirstRunAt).
		Set("deleted_at = NULL").Set("archived_at = NULL").Set("completed_at = ?", row.CompletedAt).
		Set("created_at = ?", row.CreatedAt).Set("updated_at = ?", row.UpdatedAt).Where("id = ?", taskID)
	if row.Paused && remaining > 0 {
		q.Set("deadline_at = now() + make_interval(secs => ?::double precision)", remaining)
	} else {
		q.Set("deadline_at = ?", row.DeadlineAt)
	}
	_, err := q.Exec(ctx)
	return err
}

func archiveReferenceExists(ctx context.Context, tx bun.Tx, table string, id int64) (bool, error) {
	switch table {
	case "task_categories", "llm_profiles", "companies", "tasks", "assets":
	default:
		return false, fmt.Errorf("archive reference table %q is not allowed", table)
	}
	if id <= 0 {
		return false, nil
	}
	return tx.NewSelect().Table(table).Where("id = ?", id).Exists(ctx)
}

func restoreStreamedArchiveLLMRecords(ctx context.Context, tx bun.Tx, reader io.Reader) (int64, error) {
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
		if _, err := tx.NewInsert().Model(row).ModelTableExpr("llm_records").Exec(ctx); err != nil {
			return 0, err
		}
		count++
	}
	return count, nil
}

func restoreArchiveAssets(ctx context.Context, tx bun.Tx, taskID int64, rows []dto.TaskArchiveAsset) (map[int64]int64, []string, error) {
	mapping := make(map[int64]int64, len(rows))
	warnings := []string{}
	for _, row := range rows {
		oldID := row.ID
		if oldID <= 0 {
			return nil, nil, errors.New("archived asset has invalid id")
		}
		if companyID := archiveValue(row.CompanyID); companyID > 0 {
			exists, err := archiveReferenceExists(ctx, tx, "companies", companyID)
			if err != nil {
				return nil, nil, err
			}
			if !exists {
				row.CompanyID = nil
				row.CompanySource = "explicit"
				warnings = append(warnings, fmt.Sprintf("资产 %d 的企业 %d 已删除，已恢复为未归属", oldID, companyID))
			}
		}
		if existing, found, err := findArchiveAssetNaturalID(ctx, tx, row); err != nil {
			return nil, nil, err
		} else if found {
			mapping[oldID] = existing
			if err := linkArchiveAsset(ctx, tx, taskID, existing); err != nil {
				return nil, nil, err
			}
			continue
		}
		candidate := oldID
		occupied, err := archiveReferenceExists(ctx, tx, "assets", oldID)
		if err != nil {
			return nil, nil, err
		}
		if occupied {
			if err := tx.NewSelect().ColumnExpr("nextval(pg_get_serial_sequence('assets', 'id'))").Scan(ctx, &candidate); err != nil {
				return nil, nil, err
			}
			row.ID = candidate
			warnings = append(warnings, fmt.Sprintf("资产 ID %d 已被占用，恢复为 %d", oldID, candidate))
		}
		row.TaskIDs = mergeArchiveTaskIDs(row.TaskIDs, taskID)
		res, err := tx.NewInsert().Model(&row).ModelTableExpr("assets").
			Value("open_ports", "?::jsonb[]", archiveJSONArray(row.OpenPorts)).
			Value("auth", "?::jsonb[]", archiveJSONArray(row.Auth)).
			Value("params", "?::jsonb[]", archiveJSONArray(row.Params)).
			On("CONFLICT DO NOTHING").Exec(ctx)
		if err != nil {
			return nil, nil, err
		}
		inserted, err := res.RowsAffected()
		if err != nil {
			return nil, nil, err
		}
		if inserted == 0 {
			existing, found, findErr := findArchiveAssetNaturalID(ctx, tx, row)
			if findErr != nil || !found {
				return nil, nil, errors.Join(findErr, fmt.Errorf("could not restore asset %d", oldID))
			}
			candidate = existing
			if err := linkArchiveAsset(ctx, tx, taskID, existing); err != nil {
				return nil, nil, err
			}
		}
		mapping[oldID] = candidate
	}
	return mapping, warnings, nil
}

func linkArchiveAsset(ctx context.Context, tx bun.Tx, taskID, assetID int64) error {
	_, err := tx.NewUpdate().Table("assets").
		Set("task_ids = CASE WHEN ? = ANY(task_ids) THEN task_ids ELSE array_append(task_ids, ?::bigint) END", taskID, taskID).
		Where("id = ?", assetID).Exec(ctx)
	return err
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

func findArchiveAssetNaturalID(ctx context.Context, tx bun.Tx, row dto.TaskArchiveAsset) (int64, bool, error) {
	if err := postgresTextError(archiveValue(row.Domain), archiveValue(row.IP), archiveValue(row.RecordType),
		archiveValue(row.BundleID), archiveValue(row.AppName), archiveValue(row.URL), archiveValue(row.ServiceName), archiveValue(row.Method)); err != nil {
		return 0, false, err
	}
	q := tx.NewSelect().Table("assets").Column("id").Where("type = ?", row.Type)
	switch row.Type {
	case "root_domain":
		q.Where("domain = ?", archiveValue(row.Domain))
	case "ip":
		q.Where("ip = ?", archiveValue(row.IP))
	case "subdomain":
		q.Where("domain = ?", archiveValue(row.Domain)).Where("COALESCE(record_type, '') = ?", archiveValue(row.RecordType))
	case "app":
		if bundle := archiveValue(row.BundleID); bundle != "" {
			q.Where("bundle_id = ?", bundle)
		} else {
			q.Where("bundle_id IS NULL").Where("app_name = ?", archiveValue(row.AppName))
		}
	case "service":
		if archiveValue(row.ServiceType) == "http" {
			q.Where("service_type = 'http'").Where("url = ?", archiveValue(row.URL))
		} else {
			q.Where("service_type = 'other'").Where("COALESCE(domain, '') = ?", archiveValue(row.Domain)).
				Where("COALESCE(ip, '') = ?", archiveValue(row.IP)).Where("port = ?", archiveValue(row.Port)).
				Where("service_name = ?", archiveValue(row.ServiceName))
		}
	case "endpoint":
		q.Where("url = ?", archiveValue(row.URL)).Where("method = ?", archiveValue(row.Method))
	default:
		return 0, false, fmt.Errorf("unsupported archived asset type %q", row.Type)
	}
	var id int64
	err := q.Scan(ctx, &id)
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

func restoreTaskRelations(ctx context.Context, tx bun.Tx, taskID int64, rows []dto.TaskArchiveTaskRelation) ([]string, error) {
	warnings := []string{}
	for _, row := range rows {
		exists, err := liveArchiveTaskExists(ctx, tx, row.SourceTaskID)
		if err != nil {
			return nil, err
		}
		if !exists {
			warnings = append(warnings, fmt.Sprintf("来源任务 %d 不可用，继承关系已跳过", row.SourceTaskID))
			continue
		}
		row.TaskID = taskID
		if _, err := tx.NewInsert().Model(&row).ModelTableExpr("task_relations").
			Value("created_at", "COALESCE(?::timestamptz, now())", archiveTime(row.CreatedAt)).
			On("CONFLICT DO NOTHING").Exec(ctx); err != nil {
			return nil, err
		}
	}
	return warnings, nil
}

func restoreTaskScopes(ctx context.Context, tx bun.Tx, rows []dto.TaskArchiveTaskScope) ([]string, error) {
	warnings := []string{}
	for _, row := range rows {
		if companyID := archiveValue(row.CompanyID); companyID > 0 {
			exists, err := archiveReferenceExists(ctx, tx, "companies", companyID)
			if err != nil {
				return nil, err
			}
			if !exists {
				warnings = append(warnings, fmt.Sprintf("企业 %d 已删除，关联范围已跳过", companyID))
				continue
			}
		}
		if err := postgresTextError(row.Kind, archiveValue(row.Domain), archiveValue(row.Net), archiveValue(row.Value), row.Source, archiveValue(row.Reason)); err != nil {
			return nil, err
		}
		if _, err := tx.NewInsert().Model(&row).ModelTableExpr("task_scope").
			On("CONFLICT DO NOTHING").Exec(ctx); err != nil {
			return nil, err
		}
	}
	return warnings, nil
}

func restoreTaskLLMProfiles(ctx context.Context, tx bun.Tx, rows []dto.TaskArchiveTaskLLMProfile) ([]string, error) {
	warnings := []string{}
	position := 0
	for _, row := range rows {
		exists, err := archiveReferenceExists(ctx, tx, "llm_profiles", row.ProfileID)
		if err != nil {
			return nil, err
		}
		if !exists {
			warnings = append(warnings, fmt.Sprintf("LLM 配置 %d 已删除，配置链项已跳过", row.ProfileID))
			continue
		}
		if err := postgresTextError(row.Status, archiveValue(row.LastError)); err != nil {
			return nil, err
		}
		row.Position = position
		if _, err := tx.NewInsert().Model(&row).ModelTableExpr("task_llm_profiles").
			Value("created_at", "COALESCE(?::timestamptz, now())", archiveTime(row.CreatedAt)).
			Value("updated_at", "COALESCE(?::timestamptz, now())", archiveTime(row.UpdatedAt)).
			On("CONFLICT DO NOTHING").Exec(ctx); err != nil {
			return nil, err
		}
		position++
	}
	return warnings, nil
}

func restoreInterceptRows(ctx context.Context, tx bun.Tx, rows []dto.TaskArchiveInterceptPending) error {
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
		if _, err := tx.NewInsert().Model(&row).ModelTableExpr("intercept_pending").Exec(ctx); err != nil {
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

func liveArchiveTaskExists(ctx context.Context, tx bun.Tx, id int64) (bool, error) {
	if id <= 0 {
		return false, nil
	}
	return tx.NewSelect().Table("tasks").Where("id = ?", id).Where("deleted_at IS NULL").Exists(ctx)
}

// CompleteTaskArchiveRestore removes compact metadata after every external
// component has been verified and the package has been consumed.
func (d *taskArchiveStoreImpl) CompleteTaskArchiveRestore(archiveID int64) error {
	core, err := d.core()
	if err != nil {
		return err
	}
	restored := core.NewSelect().TableExpr("tasks AS task").ColumnExpr("1").
		Where("task.id = task_archives.task_id").Where("task.deleted_at IS NULL").Where("task.archived_at IS NULL")
	res, err := core.NewDelete().Table("task_archives").Where("id = ?", archiveID).
		Where("EXISTS (?)", restored).Exec(context.Background())
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrTaskArchiveState
	}
	return nil
}

// DeleteTaskArchiveStub permanently removes the cold task after its package has
// been staged for deletion. Dependency protection is rechecked transactionally.
func (d *taskArchiveStoreImpl) DeleteTaskArchiveStub(archiveID int64) error {
	return d.withLockedArchive(archiveID, Deleting, func(ctx context.Context, tx bun.Tx, taskID, expID int64) error {
		// Even a dependent queued for deletion must be gone before removing its source.
		if err := checkArchiveDependency(ctx, archivedDependents(tx, archiveID, taskID), ErrTaskArchiveDeleteBlocked); err != nil {
			return err
		}
		if _, err := tx.NewDelete().Table("tasks").Where("id = ?", taskID).Where("archived_at IS NOT NULL").Exec(ctx); err != nil {
			return err
		}
		_, err := tx.NewDelete().Table("explorations").Where("id = ?", expID).Exec(ctx)
		return err
	})
}
