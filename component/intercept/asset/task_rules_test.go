package asset

import (
	"testing"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestTaskRulesReady(t *testing.T) {
	_, err := (&service{}).ListTaskRules(t.Context(), 7)
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Unavailable, app.Kind)
	require.EqualError(t, err, "管理后台数据源(PostgreSQL)未连接")
}

func TestTaskRulesListAndCreate(t *testing.T) {
	store := mocks.NewMockAssetStore(t)
	s := &service{global: mocks.NewMockAssetInterceptStore(t), assets: store}
	store.EXPECT().ListTaskInterceptRules(int64(7)).Return([]db.AssetInterceptRule{{ID: 1, Kind: "exact_domain", Pattern: "x"}}, nil).Once()
	out, err := s.ListTaskRules(t.Context(), 7)
	require.NoError(t, err)
	require.Equal(t, []dto.AssetInterceptRule{{ID: 1, Kind: "exact_domain", Pattern: "x"}}, out)

	store.EXPECT().CreateTaskInterceptRule(int64(7), "block", "exact_domain", "example.com", "n", true).
		Return(db.AssetInterceptRule{ID: 2, Action: "block", Kind: "exact_domain", Pattern: "example.com"}, nil).Once()
	rule, err := s.CreateTaskRule(t.Context(), 7, dto.TaskAssetInterceptRuleInput{
		Enabled: true, Kind: "exact_domain", Pattern: "  example.com  ", Note: "n",
	})
	require.NoError(t, err)
	require.Equal(t, int64(2), rule.ID)
	require.Equal(t, "block", rule.Action)
}

func TestNormalizeTaskRule(t *testing.T) {
	rule, err := NormalizeTaskRule(dto.TaskAssetInterceptRuleInput{Kind: "exact_domain", Pattern: " example.com "})
	require.NoError(t, err)
	require.Equal(t, "block", rule.Action)
	require.Equal(t, "example.com", rule.Pattern)

	_, err = NormalizeTaskRule(dto.TaskAssetInterceptRuleInput{Action: "drop", Kind: "exact_domain", Pattern: "x"})
	require.EqualError(t, err, "action 必须是 block 或 allow")
	_, err = NormalizeTaskRule(dto.TaskAssetInterceptRuleInput{Action: "allow", Kind: "unknown", Pattern: "x"})
	require.Error(t, err)
}

func TestTaskRuleMutationsKeepTaskAndRuleIDs(t *testing.T) {
	store := mocks.NewMockAssetStore(t)
	s := &service{global: mocks.NewMockAssetInterceptStore(t), assets: store}
	const taskID, ruleID int64 = 7, 2
	row := db.AssetInterceptRule{ID: ruleID, Action: "allow", Kind: "exact_domain", Pattern: "example.test", Note: "note"}
	store.EXPECT().UpdateTaskInterceptRule(taskID, ruleID, "allow", "exact_domain", "example.test", "note", false).
		Return(row, nil).Once()
	updated, err := s.UpdateTaskRule(t.Context(), taskID, ruleID, dto.TaskAssetInterceptRuleInput{
		Action: "allow", Kind: "exact_domain", Pattern: " example.test ", Note: "note",
	})
	require.NoError(t, err)
	require.Equal(t, dto.AssetInterceptRule(row), updated)

	store.EXPECT().ToggleTaskInterceptRule(taskID, ruleID, true).Return(nil).Once()
	require.NoError(t, s.ToggleTaskRule(t.Context(), taskID, ruleID, true))
	store.EXPECT().DeleteTaskInterceptRule(taskID, ruleID).Return(false, nil).Once()
	deleted, err := s.DeleteTaskRule(t.Context(), taskID, ruleID)
	require.NoError(t, err)
	require.False(t, deleted)
}

func TestTaskRulesRejectInvalidInputBeforeWriting(t *testing.T) {
	s := &service{global: mocks.NewMockAssetInterceptStore(t), assets: mocks.NewMockAssetStore(t)}
	_, createErr := s.CreateTaskRule(t.Context(), 7, dto.TaskAssetInterceptRuleInput{Action: "drop"})
	_, updateErr := s.UpdateTaskRule(t.Context(), 7, 2, dto.TaskAssetInterceptRuleInput{Kind: "exact_ip", Pattern: "invalid"})
	for _, err := range []error{createErr, updateErr} {
		var app *apperrors.Error
		require.ErrorAs(t, err, &app)
		require.Equal(t, apperrors.Invalid, app.Kind)
	}
}
