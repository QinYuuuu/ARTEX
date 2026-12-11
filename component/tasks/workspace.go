package tasks

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
)

func (s *service) taskWork(ctx context.Context, id string) (dto.TaskWorkContext, error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return dto.TaskWorkContext{}, err
	}
	work, ok := s.runtime.TaskWork(id)
	if !ok {
		return dto.TaskWorkContext{}, apperrors.New(apperrors.NotFound, "task not found")
	}
	return work, nil
}

func (s *service) requireAssets(work dto.TaskWorkContext) error {
	if !work.AssetsReady || s.assets == nil {
		return apperrors.New(apperrors.Unavailable, "asset store 未启用")
	}
	return nil
}

// PrepareAssets preserves the legacy readiness check before request decoding.
func (s *service) PrepareAssets(ctx context.Context, id string) error {
	work, err := s.taskWork(ctx, id)
	if err != nil {
		return err
	}
	return s.requireAssets(work)
}

func (s *service) Coverage(ctx context.Context, id string) (dto.TaskCoverage, error) {
	work, err := s.taskWork(ctx, id)
	if err != nil {
		return dto.TaskCoverage{}, err
	}
	if err := s.requireAssets(work); err != nil {
		return dto.TaskCoverage{}, err
	}
	if !work.CoverageEnabled {
		return dto.TaskCoverage{Enabled: false, ByType: []dto.CoverageByType{}}, nil
	}
	cov, err := s.assets.TaskCoverageWithSources(work.ID)
	if err != nil {
		return dto.TaskCoverage{}, err
	}
	out := taskCoverageDTO(cov)
	out.Enabled = true
	return out, nil
}

func (s *service) CoverageGraph(ctx context.Context, id string) (dto.TaskCoverageGraph, error) {
	work, err := s.taskWork(ctx, id)
	if err != nil {
		return dto.TaskCoverageGraph{}, err
	}
	if err := s.requireAssets(work); err != nil {
		return dto.TaskCoverageGraph{}, err
	}
	graph, err := s.assets.BuildCoverageGraph(work.ID, work.ExplorationID)
	if err != nil {
		return dto.TaskCoverageGraph{}, err
	}
	return taskCoverageGraphDTO(graph), nil
}

func (s *service) AssetRefs(ctx context.Context, id string, assetID int64) (dto.TaskAssetRefs, error) {
	work, err := s.taskWork(ctx, id)
	if err != nil {
		return dto.TaskAssetRefs{}, err
	}
	if s.pg == nil {
		return dto.TaskAssetRefs{}, apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	refs, err := db.NewExplorationStoreWithDB(s.pg, work.ExplorationID).AssetRefsWithSources(assetID)
	if err != nil {
		return dto.TaskAssetRefs{}, err
	}
	out := dto.TaskAssetRefs{
		Intents:  []dto.TaskAssetRef{},
		Facts:    []dto.TaskAssetRef{},
		Findings: []dto.TaskAssetRef{},
	}
	for _, ref := range refs {
		item := dto.TaskAssetRef{ID: ref.ID, Kind: ref.Kind, State: ref.State, Summary: ref.Summary, Inherited: ref.Inherited}
		if ref.SourceTaskID > 0 {
			item.SourceTaskID = strconv.FormatInt(ref.SourceTaskID, 10)
		}
		switch ref.Kind {
		case "intent":
			out.Intents = append(out.Intents, item)
		case "fact":
			out.Facts = append(out.Facts, item)
		case "finding":
			out.Findings = append(out.Findings, item)
		}
	}
	return out, nil
}

func (s *service) IntentAssets(ctx context.Context, id string) ([]dto.IntentAsset, error) {
	work, err := s.taskWork(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.requireAssets(work); err != nil {
		return nil, err
	}
	rows, err := s.assets.IntentAssets(work.ID)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, nil
	}
	out := make([]dto.IntentAsset, 0, len(rows))
	for _, row := range rows {
		out = append(out, dto.IntentAsset{
			IntentID: row.IntentID, AssetID: row.AssetID, Type: row.Type, Label: row.Label,
			Source: row.Source, SourceSummary: row.SourceSummary, SourceNodeID: row.SourceNodeID,
			SourceTaskID: row.SourceTaskID, Inherited: row.Inherited,
		})
	}
	return out, nil
}

func (s *service) AttachAssets(ctx context.Context, id string, in dto.TaskAssetAttachInput) (dto.TaskAssetAttachResult, error) {
	work, err := s.taskWork(ctx, id)
	if err != nil {
		return dto.TaskAssetAttachResult{}, err
	}
	if err := s.requireAssets(work); err != nil {
		return dto.TaskAssetAttachResult{}, err
	}
	in.SourceSummary = strings.TrimSpace(in.SourceSummary)
	if in.Scope != nil && len(in.AssetIDs) > 0 {
		return dto.TaskAssetAttachResult{}, apperrors.New(apperrors.Invalid, "scope 与 asset_ids 不能同时提交")
	}
	if in.Scope != nil {
		inputs := make([]db.ScopeInput, len(in.Scope))
		for i, input := range in.Scope {
			inputs[i] = db.ScopeInput(input)
		}
		mutation, err := s.assets.RegisterTaskAssetScopes(work.ID, inputs)
		if err != nil {
			return dto.TaskAssetAttachResult{}, taskAssetError(err)
		}
		s.runtime.NotifyTask(id)
		return dto.TaskAssetAttachResult{Scope: &dto.TaskAssetScopeMutation{
			Requested: mutation.Requested, AssetsLinked: mutation.AssetsLinked,
			AssetsExisting: mutation.AssetsExisting, ScopesAdded: mutation.ScopesAdded,
			ScopesExisting: mutation.ScopesExisting,
		}}, nil
	}
	mutation, err := s.assets.AttachAssetsToTask(work.ID, in.AssetIDs, in.SourceSummary)
	if err != nil {
		return dto.TaskAssetAttachResult{}, taskAssetError(err)
	}
	s.runtime.NotifyTask(id)
	return dto.TaskAssetAttachResult{Mutation: &dto.TaskAssetMutation{
		Requested: mutation.Requested, Attached: mutation.Attached, Existing: mutation.Existing,
	}}, nil
}

func (s *service) DetachAsset(ctx context.Context, id string, assetID int64) (int64, error) {
	work, err := s.taskWork(ctx, id)
	if err != nil {
		return 0, err
	}
	if err := s.requireAssets(work); err != nil {
		return 0, err
	}
	detached, err := s.assets.DetachAssetFromTask(work.ID, assetID)
	if err != nil {
		return 0, taskAssetError(err)
	}
	if !detached {
		return 0, apperrors.New(apperrors.NotFound, "asset is not associated with this task")
	}
	s.runtime.NotifyTask(id)
	return assetID, nil
}

func (s *service) ListScope(ctx context.Context, id string) ([]dto.TaskScope, error) {
	work, err := s.taskWork(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.requireAssets(work); err != nil {
		return nil, err
	}
	rows, err := s.assets.ListTaskScopeWithSources(work.ID)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, nil
	}
	out := make([]dto.TaskScope, 0, len(rows))
	for _, row := range rows {
		out = append(out, taskScopeDTO(row))
	}
	return out, nil
}

func (s *service) AddScope(ctx context.Context, id string, in dto.TaskScopeAddInput) (dto.TaskScope, error) {
	work, err := s.taskWork(ctx, id)
	if err != nil {
		return dto.TaskScope{}, err
	}
	if err := s.requireAssets(work); err != nil {
		return dto.TaskScope{}, err
	}
	row, err := s.assets.AddAgentScope(work.ID, in.Kind, in.Value, in.Reason, "manual")
	if err != nil {
		return dto.TaskScope{}, apperrors.New(apperrors.Invalid, err.Error())
	}
	return taskScopeDTO(row), nil
}

func (s *service) DeleteScope(ctx context.Context, id string, scopeID int64) error {
	work, err := s.taskWork(ctx, id)
	if err != nil {
		return err
	}
	if err := s.requireAssets(work); err != nil {
		return err
	}
	deleted, err := s.assets.DeleteTaskScope(work.ID, scopeID)
	if err != nil {
		return err
	}
	if !deleted {
		return apperrors.New(apperrors.NotFound, "scope row not found")
	}
	return nil
}

func taskAssetError(err error) error {
	switch {
	case errors.Is(err, db.ErrTaskAssetInvalid):
		return apperrors.New(apperrors.Invalid, err.Error())
	case errors.Is(err, db.ErrTaskAssetTaskNotFound), errors.Is(err, db.ErrTaskAssetAssetNotFound):
		return apperrors.New(apperrors.NotFound, err.Error())
	default:
		return err
	}
}

func taskCoverageDTO(in *db.Coverage) dto.TaskCoverage {
	out := dto.TaskCoverage{
		Enabled: in.Enabled, ScopeRows: in.ScopeRows, Denominator: in.Denominator,
		Tested: in.Tested, Pct: in.Pct,
	}
	if in.ByType != nil {
		out.ByType = make([]dto.CoverageByType, 0, len(in.ByType))
		for _, row := range in.ByType {
			out.ByType = append(out.ByType, dto.CoverageByType(row))
		}
	}
	return out
}

func taskCoverageGraphDTO(in *db.CoverageGraphData) dto.TaskCoverageGraph {
	out := dto.TaskCoverageGraph{}
	if in.Nodes != nil {
		out.Nodes = make([]dto.TaskCoverageGraphNode, 0, len(in.Nodes))
		for _, node := range in.Nodes {
			out.Nodes = append(out.Nodes, dto.TaskCoverageGraphNode(node))
		}
	}
	if in.Edges != nil {
		out.Edges = make([]dto.TaskCoverageGraphEdge, 0, len(in.Edges))
		for _, edge := range in.Edges {
			out.Edges = append(out.Edges, dto.TaskCoverageGraphEdge(edge))
		}
	}
	return out
}

func taskScopeDTO(in db.TaskScope) dto.TaskScope {
	return dto.TaskScope(in)
}
