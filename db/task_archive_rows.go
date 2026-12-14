package db

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/uptrace/bun"
)

func (d *taskArchiveStoreImpl) archiveTables(ctx context.Context, tx bun.Tx, taskID, expID int64) (dto.TaskArchiveTables, error) {
	var out dto.TaskArchiveTables
	var err error
	task, err := d.archiveTask(ctx, tx, taskID)
	if err != nil {
		return dto.TaskArchiveTables{}, fmt.Errorf("read Tasks: %w", err)
	}
	out.Tasks = []dto.TaskArchiveTask{}
	if task != nil {
		out.Tasks = append(out.Tasks, *task)
	}
	exploration, err := d.archiveExploration(ctx, tx, expID)
	if err != nil {
		return dto.TaskArchiveTables{}, fmt.Errorf("read Explorations: %w", err)
	}
	out.Explorations = []dto.TaskArchiveExploration{}
	if exploration != nil {
		out.Explorations = append(out.Explorations, *exploration)
	}
	out.ExplorationNodes, err = d.archiveNodes(ctx, tx, expID)
	if err != nil {
		return dto.TaskArchiveTables{}, fmt.Errorf("read ExplorationNodes: %w", err)
	}
	out.ExplorationEdges, err = d.archiveEdges(ctx, tx, expID)
	if err != nil {
		return dto.TaskArchiveTables{}, fmt.Errorf("read ExplorationEdges: %w", err)
	}
	out.ExplorationAnchors, err = d.archiveAnchors(ctx, tx, expID)
	if err != nil {
		return dto.TaskArchiveTables{}, fmt.Errorf("read ExplorationAnchors: %w", err)
	}
	out.TaskConstraints, err = d.archiveConstraints(ctx, tx, expID)
	if err != nil {
		return dto.TaskArchiveTables{}, fmt.Errorf("read TaskConstraints: %w", err)
	}
	out.Activity, err = d.archiveActivity(ctx, tx, expID)
	if err != nil {
		return dto.TaskArchiveTables{}, fmt.Errorf("read Activity: %w", err)
	}
	out.TaskRelations, err = d.archiveTaskRelations(ctx, tx, taskID)
	if err != nil {
		return dto.TaskArchiveTables{}, fmt.Errorf("read TaskRelations: %w", err)
	}
	out.TaskAssetLinks, err = d.archiveTaskAssetLinks(ctx, tx, taskID)
	if err != nil {
		return dto.TaskArchiveTables{}, fmt.Errorf("read TaskAssetLinks: %w", err)
	}
	out.TaskLLMProfiles, err = d.archiveTaskProfiles(ctx, tx, taskID)
	if err != nil {
		return dto.TaskArchiveTables{}, fmt.Errorf("read TaskLLMProfiles: %w", err)
	}
	out.TaskScope, err = d.archiveTaskScopes(ctx, tx, taskID)
	if err != nil {
		return dto.TaskArchiveTables{}, fmt.Errorf("read TaskScope: %w", err)
	}
	out.Findings, err = d.archiveFindings(ctx, tx, taskID)
	if err != nil {
		return dto.TaskArchiveTables{}, fmt.Errorf("read Findings: %w", err)
	}
	out.FindingTrafficBindings, err = d.archiveTrafficBindings(ctx, tx, taskID)
	if err != nil {
		return dto.TaskArchiveTables{}, fmt.Errorf("read FindingTrafficBindings: %w", err)
	}
	out.TrafficEvidenceSnapshots, err = d.archiveTrafficSnapshots(ctx, tx, taskID)
	if err != nil {
		return dto.TaskArchiveTables{}, fmt.Errorf("read TrafficEvidenceSnapshots: %w", err)
	}
	out.LLMUsage, err = d.archiveLLMUsage(ctx, tx, taskID, expID)
	if err != nil {
		return dto.TaskArchiveTables{}, fmt.Errorf("read LLMUsage: %w", err)
	}
	out.SkillUsage, err = d.archiveSkillUsage(ctx, tx, taskID, expID)
	if err != nil {
		return dto.TaskArchiveTables{}, fmt.Errorf("read SkillUsage: %w", err)
	}
	out.ToolUsage, err = d.archiveToolUsage(ctx, tx, taskID, expID)
	if err != nil {
		return dto.TaskArchiveTables{}, fmt.Errorf("read ToolUsage: %w", err)
	}
	out.InterceptPending, err = d.archiveIntercepts(ctx, tx, taskID)
	if err != nil {
		return dto.TaskArchiveTables{}, fmt.Errorf("read InterceptPending: %w", err)
	}
	out.SideQuestionSessions, err = d.archiveSideQuestionSessions(ctx, tx, taskID)
	if err != nil {
		return dto.TaskArchiveTables{}, fmt.Errorf("read SideQuestionSessions: %w", err)
	}
	out.SideQuestionRequests, err = d.archiveSideQuestionRequests(ctx, tx, taskID)
	if err != nil {
		return dto.TaskArchiveTables{}, fmt.Errorf("read SideQuestionRequests: %w", err)
	}
	out.Assets, err = d.archiveAssets(ctx, tx, taskID, expID)
	if err != nil {
		return dto.TaskArchiveTables{}, fmt.Errorf("read Assets: %w", err)
	}
	return out, nil
}

func (d *taskArchiveStoreImpl) archiveTask(ctx context.Context, tx bun.Tx, taskID int64) (*dto.TaskArchiveTask, error) {
	query := tx.NewSelect().Table("tasks").Where("id = ?", taskID)
	rows, err := tx.NewSelect().ColumnExpr("row_to_json(row_data)::text").TableExpr("(?) AS row_data", query).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dto.TaskArchiveTask{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row dto.TaskArchiveTask
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}
	return &out[0], nil
}

func (d *taskArchiveStoreImpl) archiveTaskRelations(ctx context.Context, tx bun.Tx, taskID int64) ([]dto.TaskArchiveTaskRelation, error) {
	query := tx.NewSelect().Table("task_relations").Where("task_id = ?", taskID).Order("created_at", "source_task_id")
	rows, err := tx.NewSelect().ColumnExpr("row_to_json(row_data)::text").TableExpr("(?) AS row_data", query).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dto.TaskArchiveTaskRelation{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row dto.TaskArchiveTaskRelation
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *taskArchiveStoreImpl) archiveTaskAssetLinks(ctx context.Context, tx bun.Tx, taskID int64) ([]dto.TaskArchiveTaskAssetLink, error) {
	query := tx.NewSelect().Table("task_asset_links").Where("task_id = ?", taskID).Order("asset_id")
	rows, err := tx.NewSelect().ColumnExpr("row_to_json(row_data)::text").TableExpr("(?) AS row_data", query).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dto.TaskArchiveTaskAssetLink{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row dto.TaskArchiveTaskAssetLink
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *taskArchiveStoreImpl) archiveTaskProfiles(ctx context.Context, tx bun.Tx, taskID int64) ([]dto.TaskArchiveTaskLLMProfile, error) {
	query := tx.NewSelect().Table("task_llm_profiles").Where("task_id = ?", taskID).Order("position")
	rows, err := tx.NewSelect().ColumnExpr("row_to_json(row_data)::text").TableExpr("(?) AS row_data", query).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dto.TaskArchiveTaskLLMProfile{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row dto.TaskArchiveTaskLLMProfile
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *taskArchiveStoreImpl) archiveExploration(ctx context.Context, tx bun.Tx, expID int64) (*dto.TaskArchiveExploration, error) {
	query := tx.NewSelect().Table("explorations").Where("id = ?", expID)
	rows, err := tx.NewSelect().ColumnExpr("row_to_json(row_data)::text").TableExpr("(?) AS row_data", query).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dto.TaskArchiveExploration{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row dto.TaskArchiveExploration
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}
	return &out[0], nil
}

func (d *taskArchiveStoreImpl) archiveNodes(ctx context.Context, tx bun.Tx, expID int64) ([]dto.TaskArchiveExplorationNode, error) {
	query := tx.NewSelect().Table("exploration_nodes").Where("exploration_id = ?", expID).Order("id")
	rows, err := tx.NewSelect().ColumnExpr("row_to_json(row_data)::text").TableExpr("(?) AS row_data", query).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dto.TaskArchiveExplorationNode{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row dto.TaskArchiveExplorationNode
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *taskArchiveStoreImpl) archiveEdges(ctx context.Context, tx bun.Tx, expID int64) ([]dto.TaskArchiveExplorationEdge, error) {
	query := tx.NewSelect().Table("exploration_edges").Where("exploration_id = ?", expID).Order("src_id", "dst_id")
	rows, err := tx.NewSelect().ColumnExpr("row_to_json(row_data)::text").TableExpr("(?) AS row_data", query).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dto.TaskArchiveExplorationEdge{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row dto.TaskArchiveExplorationEdge
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *taskArchiveStoreImpl) archiveAnchors(ctx context.Context, tx bun.Tx, expID int64) ([]dto.TaskArchiveExplorationAnchor, error) {
	query := tx.NewSelect().TableExpr("exploration_anchors AS anchor").ColumnExpr("anchor.*").
		Join("JOIN exploration_nodes AS node ON node.id = anchor.node_id").Where("node.exploration_id = ?", expID).Order("node_id", "asset_id")
	rows, err := tx.NewSelect().ColumnExpr("row_to_json(row_data)::text").TableExpr("(?) AS row_data", query).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dto.TaskArchiveExplorationAnchor{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row dto.TaskArchiveExplorationAnchor
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *taskArchiveStoreImpl) archiveConstraints(ctx context.Context, tx bun.Tx, expID int64) ([]dto.TaskArchiveTaskConstraint, error) {
	query := tx.NewSelect().Table("task_constraints").Where("exploration_id = ?", expID).Order("id")
	rows, err := tx.NewSelect().ColumnExpr("row_to_json(row_data)::text").TableExpr("(?) AS row_data", query).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dto.TaskArchiveTaskConstraint{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row dto.TaskArchiveTaskConstraint
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *taskArchiveStoreImpl) archiveActivity(ctx context.Context, tx bun.Tx, expID int64) ([]dto.TaskArchiveActivity, error) {
	query := tx.NewSelect().Table("activity").Where("exploration_id = ?", expID).Order("id")
	rows, err := tx.NewSelect().ColumnExpr("row_to_json(row_data)::text").TableExpr("(?) AS row_data", query).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dto.TaskArchiveActivity{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row dto.TaskArchiveActivity
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *taskArchiveStoreImpl) archiveAssets(ctx context.Context, tx bun.Tx, taskID, expID int64) ([]dto.TaskArchiveAsset, error) {
	query := tx.NewSelect().TableExpr("assets AS asset").ColumnExpr("asset.*").Where("asset.id IN (?)", d.archiveAssetIDsQuery(tx, taskID, expID)).Order("asset.id")
	rows, err := tx.NewSelect().ColumnExpr("row_to_json(row_data)::text").TableExpr("(?) AS row_data", query).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dto.TaskArchiveAsset{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row dto.TaskArchiveAsset
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *taskArchiveStoreImpl) archiveAssetIDsQuery(tx bun.Tx, taskID, expID int64) *bun.SelectQuery {
	return tx.NewSelect().Table("assets").Column("id").Where("? = ANY(task_ids)", taskID).
		Union(tx.NewSelect().Table("task_asset_links").Column("asset_id").Where("task_id = ?", taskID)).
		Union(tx.NewSelect().TableExpr("exploration_anchors AS anchor").Column("anchor.asset_id").
			Join("JOIN exploration_nodes AS node ON node.id = anchor.node_id").Where("node.exploration_id = ?", expID)).
		Union(tx.NewSelect().TableExpr("findings AS finding").ColumnExpr("value::bigint").
			Join("CROSS JOIN LATERAL jsonb_array_elements_text(CASE WHEN jsonb_typeof(finding.asset_ids) = 'array' THEN finding.asset_ids ELSE '[]'::jsonb END) AS value").
			Where("finding.task_id = ?", taskID).Where("value ~ '^[0-9]+$'"))
}

func (d *taskArchiveStoreImpl) archiveTaskScopes(ctx context.Context, tx bun.Tx, taskID int64) ([]dto.TaskArchiveTaskScope, error) {
	query := tx.NewSelect().Table("task_scope").Where("task_id = ?", taskID).Order("id")
	rows, err := tx.NewSelect().ColumnExpr("row_to_json(row_data)::text").TableExpr("(?) AS row_data", query).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dto.TaskArchiveTaskScope{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row dto.TaskArchiveTaskScope
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *taskArchiveStoreImpl) archiveFindings(ctx context.Context, tx bun.Tx, taskID int64) ([]dto.TaskArchiveFinding, error) {
	query := tx.NewSelect().Table("findings").Where("task_id = ?", taskID).Order("id")
	rows, err := tx.NewSelect().ColumnExpr("row_to_json(row_data)::text").TableExpr("(?) AS row_data", query).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dto.TaskArchiveFinding{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row dto.TaskArchiveFinding
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *taskArchiveStoreImpl) archiveTrafficBindings(ctx context.Context, tx bun.Tx, taskID int64) ([]dto.TaskArchiveFindingTrafficBinding, error) {
	query := tx.NewSelect().TableExpr("finding_traffic_bindings AS b").ColumnExpr("b.*").
		Join("JOIN findings AS f ON f.id = b.finding_id").Where("f.task_id = ?", taskID).Order("b.finding_id", "b.position", "b.id")
	rows, err := tx.NewSelect().ColumnExpr("row_to_json(row_data)::text").TableExpr("(?) AS row_data", query).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dto.TaskArchiveFindingTrafficBinding{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row dto.TaskArchiveFindingTrafficBinding
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *taskArchiveStoreImpl) archiveTrafficSnapshots(ctx context.Context, tx bun.Tx, taskID int64) ([]dto.TaskArchiveTrafficEvidenceSnapshot, error) {
	query := tx.NewSelect().TableExpr("traffic_evidence_snapshots AS s").ColumnExpr("s.*").
		Where("EXISTS (?)", tx.NewSelect().TableExpr("finding_traffic_bindings AS b").ColumnExpr("1").
			Join("JOIN findings AS f ON f.id = b.finding_id").Where("b.snapshot_id = s.id").Where("f.task_id = ?", taskID)).Order("s.id")
	rows, err := tx.NewSelect().ColumnExpr("row_to_json(row_data)::text").TableExpr("(?) AS row_data", query).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dto.TaskArchiveTrafficEvidenceSnapshot{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row dto.TaskArchiveTrafficEvidenceSnapshot
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *taskArchiveStoreImpl) archiveLLMUsage(ctx context.Context, tx bun.Tx, taskID, expID int64) ([]dto.TaskArchiveLLMUsage, error) {
	taskKey := strconv.FormatInt(taskID, 10)
	query := tx.NewSelect().Table("llm_usage").Where("COALESCE(task_id, '') = ? OR exploration_id = ?", taskKey, expID).Order("id")
	rows, err := tx.NewSelect().ColumnExpr("row_to_json(row_data)::text").TableExpr("(?) AS row_data", query).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dto.TaskArchiveLLMUsage{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row dto.TaskArchiveLLMUsage
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *taskArchiveStoreImpl) archiveSkillUsage(ctx context.Context, tx bun.Tx, taskID, expID int64) ([]dto.TaskArchiveSkillUsage, error) {
	query := tx.NewSelect().Table("skill_usage").Where("task_id = ? OR exploration_id = ?", taskID, expID).Order("id")
	rows, err := tx.NewSelect().ColumnExpr("row_to_json(row_data)::text").TableExpr("(?) AS row_data", query).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dto.TaskArchiveSkillUsage{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row dto.TaskArchiveSkillUsage
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *taskArchiveStoreImpl) archiveToolUsage(ctx context.Context, tx bun.Tx, taskID, expID int64) ([]dto.TaskArchiveToolUsage, error) {
	query := tx.NewSelect().Table("tool_usage").Where("task_id = ? OR exploration_id = ?", taskID, expID).Order("id")
	rows, err := tx.NewSelect().ColumnExpr("row_to_json(row_data)::text").TableExpr("(?) AS row_data", query).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dto.TaskArchiveToolUsage{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row dto.TaskArchiveToolUsage
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *taskArchiveStoreImpl) archiveIntercepts(ctx context.Context, tx bun.Tx, taskID int64) ([]dto.TaskArchiveInterceptPending, error) {
	taskKey := strconv.FormatInt(taskID, 10)
	query := tx.NewSelect().Table("intercept_pending").Where("COALESCE(task_id, '') = ?", taskKey).Order("id")
	rows, err := tx.NewSelect().ColumnExpr("row_to_json(row_data)::text").TableExpr("(?) AS row_data", query).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dto.TaskArchiveInterceptPending{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row dto.TaskArchiveInterceptPending
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *taskArchiveStoreImpl) archiveSideQuestionSessions(ctx context.Context, tx bun.Tx, taskID int64) ([]dto.TaskArchiveSideQuestionSession, error) {
	query := tx.NewSelect().Table("side_question_sessions").Where("task_id = ?", taskID).Order("session_key")
	rows, err := tx.NewSelect().ColumnExpr("row_to_json(row_data)::text").TableExpr("(?) AS row_data", query).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dto.TaskArchiveSideQuestionSession{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row dto.TaskArchiveSideQuestionSession
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *taskArchiveStoreImpl) archiveSideQuestionRequests(ctx context.Context, tx bun.Tx, taskID int64) ([]dto.TaskArchiveSideQuestionRequest, error) {
	query := tx.NewSelect().TableExpr("side_question_requests AS r").ColumnExpr("r.*").
		Join("JOIN side_question_sessions AS s ON s.session_key = r.session_key").Where("s.task_id = ?", taskID).Order("r.ordinal")
	rows, err := tx.NewSelect().ColumnExpr("row_to_json(row_data)::text").TableExpr("(?) AS row_data", query).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dto.TaskArchiveSideQuestionRequest{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row dto.TaskArchiveSideQuestionRequest
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

const archiveLLMRecordPageSize = 32

func (d *taskArchiveStoreImpl) archiveLLMRecords(ctx context.Context, tx bun.Tx, taskID int64, output chan<- dto.TaskArchiveLLMRecord) ([]dto.TaskArchiveLLMRecord, int64, error) {
	records := []dto.TaskArchiveLLMRecord{}
	var afterID, count int64
	for {
		rows, err := d.archiveLLMRecordPage(ctx, tx, taskID, afterID)
		if err != nil {
			return nil, 0, fmt.Errorf("read llm_records: %w", err)
		}
		for _, row := range rows {
			if output == nil {
				records = append(records, row)
			} else {
				select {
				case output <- row:
				case <-ctx.Done():
					return nil, 0, ctx.Err()
				}
			}
			afterID = row.ID
			count++
		}
		if len(rows) < archiveLLMRecordPageSize {
			break
		}
	}
	return records, count, nil
}

func (d *taskArchiveStoreImpl) archiveLLMRecordPage(ctx context.Context, tx bun.Tx, taskID, afterID int64) ([]dto.TaskArchiveLLMRecord, error) {
	rows := []dto.TaskArchiveLLMRecord{}
	err := tx.NewSelect().Model(&rows).ModelTableExpr("llm_records AS task_archive_llm_record").
		Where("task_id = ?", strconv.FormatInt(taskID, 10)).Where("id > ?", afterID).
		Order("id").Limit(archiveLLMRecordPageSize).Scan(ctx)
	if err != nil {
		return nil, err
	}
	return rows, nil
}
