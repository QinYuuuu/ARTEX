package tasks

import (
	"errors"
	"testing"

	dbmock "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func workspaceRegistry(t *testing.T, coverage bool) *mockruntime.MockTaskRegistry {
	t.Helper()
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().WorkContext("7").Return(dto.TaskWorkContext{ID: 7, ExplorationID: 70, CoverageEnabled: coverage}, true)
	return registry
}

func TestAssetRefsUsesExplorationAnchorStore(t *testing.T) {
	store := dbmock.NewMockExplorationAnchorStore(t)
	s := &service{registry: workspaceRegistry(t, false), anchors: func(id int64) db.ExplorationAnchorStore {
		require.Equal(t, int64(70), id)
		return store
	}}
	store.EXPECT().AssetRefsWithSources(int64(9)).Return([]db.AssetRef{{
		ID: 3, Kind: "fact", State: "open", Summary: "reference", Inherited: true, SourceTaskID: 5,
	}}, nil).Once()
	out, err := s.AssetRefs(t.Context(), "7", 9)
	require.NoError(t, err)
	require.Empty(t, out.Intents)
	require.NotNil(t, out.Intents)
	require.Equal(t, []dto.TaskAssetRef{{ID: 3, Kind: "fact", State: "open", Summary: "reference", Inherited: true, SourceTaskID: "5"}}, out.Facts)
	require.Empty(t, out.Findings)
	require.NotNil(t, out.Findings)

	s.anchors = func(int64) db.ExplorationAnchorStore { return nil }
	_, err = s.AssetRefs(t.Context(), "7", 9)
	var unavailable *apperrors.Error
	require.ErrorAs(t, err, &unavailable)
	require.Equal(t, apperrors.Unavailable, unavailable.Kind)
	require.EqualError(t, err, "管理后台数据源(PostgreSQL)未连接")
}

func TestCoverageDisabledAndReady(t *testing.T) {
	store := dbmock.NewMockAssetStore(t)
	s := &service{registry: workspaceRegistry(t, false), assets: store}
	out, err := s.Coverage(t.Context(), "7")
	require.NoError(t, err)
	require.Equal(t, dto.TaskCoverage{Enabled: false, ByType: []dto.CoverageByType{}}, out)

	s.registry = workspaceRegistry(t, true)
	store.EXPECT().TaskCoverageWithSources(int64(7)).Return(&db.Coverage{ScopeRows: 1, Denominator: 2, Tested: 1, ByType: []db.CoverageByType{{Type: "domain", Total: 2, Tested: 1}}}, nil).Once()
	out, err = s.Coverage(t.Context(), "7")
	require.NoError(t, err)
	require.True(t, out.Enabled)
	require.Equal(t, []dto.CoverageByType{{Type: "domain", Total: 2, Tested: 1}}, out.ByType)

	s.assets = nil
	_, err = s.Coverage(t.Context(), "7")
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Unavailable, app.Kind)
	require.EqualError(t, err, "asset store 未启用")
}

func TestAttachConflictAndBranches(t *testing.T) {
	store := dbmock.NewMockAssetStore(t)
	registry := workspaceRegistry(t, false)
	s := &service{registry: registry, assets: store}

	_, err := s.AttachAssets(t.Context(), "7", dto.TaskAssetAttachInput{
		AssetIDs: []int64{1}, Scope: dto.CompanyScopeInputs{{Value: "x"}},
	})
	require.EqualError(t, err, "scope 与 asset_ids 不能同时提交")

	scope := store.EXPECT().RegisterTaskAssetScopes([]dto.TaskScope{{
		TaskID: 7, Kind: "keyword", Value: "x", Source: "manual", Reason: "用户在测试资产页手工新增",
	}}).Return(dto.TaskAssetScopeMutation{Requested: 1, ScopesAdded: 1}, nil).Once()
	registry.EXPECT().Notify("7").Once().NotBefore(scope)
	out, err := s.AttachAssets(t.Context(), "7", dto.TaskAssetAttachInput{Scope: dto.CompanyScopeInputs{{Value: "x"}}})
	require.NoError(t, err)
	require.Equal(t, &dto.TaskAssetScopeMutation{Requested: 1, ScopesAdded: 1}, out.Scope)

	attach := store.EXPECT().AttachAssetsToTask(int64(7), []int64{1, 2}, "src").Return(db.TaskAssetMutation{Requested: 2, Attached: 1, Existing: 1}, nil).Once()
	registry.EXPECT().Notify("7").Once().NotBefore(attach)
	out, err = s.AttachAssets(t.Context(), "7", dto.TaskAssetAttachInput{AssetIDs: []int64{1, 2}, SourceSummary: "  src  "})
	require.NoError(t, err)
	require.Equal(t, &dto.TaskAssetMutation{Requested: 2, Attached: 1, Existing: 1}, out.Mutation)
}

func TestDetachAndScopeErrors(t *testing.T) {
	store := dbmock.NewMockAssetStore(t)
	s := &service{registry: workspaceRegistry(t, false), assets: store}

	store.EXPECT().DetachAssetFromTask(int64(7), int64(9)).Return(false, nil).Once()
	_, err := s.DetachAsset(t.Context(), "7", 9)
	require.EqualError(t, err, "asset is not associated with this task")

	_, err = s.AddScope(t.Context(), "7", dto.TaskScopeAddInput{Kind: "bad", Value: "v", Reason: "r"})
	require.EqualError(t, err, "不支持的 kind: bad（company/root_domain/subdomain/ip/cidr/icp/keyword）")
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Invalid, app.Kind)

	scopes := dbmock.NewMockTaskScopeStore(t)
	store.EXPECT().TaskScopes().Return(scopes).Twice()
	scopes.EXPECT().Delete(t.Context(), int64(7), int64(9)).Return(false, nil).Once()
	require.EqualError(t, s.DeleteScope(t.Context(), "7", 9), "scope row not found")

	scopes.EXPECT().ListWithSources(t.Context(), int64(7)).Return(nil, nil).Once()
	rows, err := s.ListScope(t.Context(), "7")
	require.NoError(t, err)
	require.Nil(t, rows)
}

func TestIntentAssetsPreservesNil(t *testing.T) {
	store := dbmock.NewMockAssetStore(t)
	store.EXPECT().IntentAssets(int64(7)).Return(nil, nil).Once()
	s := &service{registry: workspaceRegistry(t, false), assets: store}
	out, err := s.IntentAssets(t.Context(), "7")
	require.NoError(t, err)
	require.Nil(t, out)

	store.EXPECT().IntentAssets(int64(7)).Return([]db.IntentAsset{{IntentID: 1, AssetID: 2, Type: "domain"}}, nil).Once()
	out, err = s.IntentAssets(t.Context(), "7")
	require.NoError(t, err)
	require.Equal(t, []dto.IntentAsset{{IntentID: 1, AssetID: 2, Type: "domain"}}, out)
}

func TestAssetChangesNotifyOnlyAfterSuccessfulWrites(t *testing.T) {
	store := dbmock.NewMockAssetStore(t)
	registry := workspaceRegistry(t, false)
	s := &service{registry: registry, assets: store}
	failure := errors.New("write failed")
	store.EXPECT().AttachAssetsToTask(int64(7), []int64{9}, "src").Return(db.TaskAssetMutation{}, failure).Once()
	_, err := s.AttachAssets(t.Context(), "7", dto.TaskAssetAttachInput{AssetIDs: []int64{9}, SourceSummary: "src"})
	require.ErrorIs(t, err, failure)
	store.EXPECT().DetachAssetFromTask(int64(7), int64(9)).Return(false, failure).Once()
	_, err = s.DetachAsset(t.Context(), "7", 9)
	require.ErrorIs(t, err, failure)

	detach := store.EXPECT().DetachAssetFromTask(int64(7), int64(9)).Return(true, nil).Once()
	registry.EXPECT().Notify("7").Once().NotBefore(detach)
	id, err := s.DetachAsset(t.Context(), "7", 9)
	require.NoError(t, err)
	require.EqualValues(t, 9, id)
}

func TestAttachInvalidScopeSkipsWriteAndNotify(t *testing.T) {
	s := &service{registry: workspaceRegistry(t, false), assets: dbmock.NewMockAssetStore(t)}
	_, err := s.AttachAssets(t.Context(), "7", dto.TaskAssetAttachInput{Scope: dto.CompanyScopeInputs{}})
	require.EqualError(t, err, "invalid task asset association: scope is required")
	_, err = s.AttachAssets(t.Context(), "7", dto.TaskAssetAttachInput{
		Scope: dto.CompanyScopeInputs{{Value: "example.com"}, {Kind: "ip", Value: "bad"}},
	})
	require.EqualError(t, err, "invalid task asset association: 第 2 条范围无效: 无法识别为有效域名/IP/CIDR: bad")
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Invalid, app.Kind)
}

func TestAddScopePreservesManualSource(t *testing.T) {
	store := dbmock.NewMockAssetStore(t)
	scopes := dbmock.NewMockTaskScopeStore(t)
	s := &service{registry: workspaceRegistry(t, false), assets: store}
	want := dto.TaskScope{TaskID: 7, Kind: "root_domain", Domain: "example.com", Reason: "test", Source: "manual"}
	store.EXPECT().TaskScopes().Return(scopes).Once()
	scopes.EXPECT().Upsert(t.Context(), want).Return(true, nil).Once()
	got, err := s.AddScope(t.Context(), "7", dto.TaskScopeAddInput{Kind: "root_domain", Value: "API.Example.com:443", Reason: "test"})
	require.NoError(t, err)
	require.Equal(t, want, got)
}
