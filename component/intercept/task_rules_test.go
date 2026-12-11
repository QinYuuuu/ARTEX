package intercept

import (
	"testing"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestTaskRulesReady(t *testing.T) {
	_, err := (&taskAssetRules{}).ListRules(t.Context(), 7)
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Unavailable, app.Kind)
	require.EqualError(t, err, "管理后台数据源(PostgreSQL)未连接")
}

func TestTaskRulesListAndCreate(t *testing.T) {
	store := mocks.NewMockAssetStore(t)
	s := &taskAssetRules{store: store}
	store.EXPECT().ListTaskInterceptRules(int64(7)).Return([]db.AssetInterceptRule{{ID: 1, Kind: "exact_domain", Pattern: "x"}}, nil).Once()
	out, err := s.ListRules(t.Context(), 7)
	require.NoError(t, err)
	require.Equal(t, []dto.AssetInterceptRule{{ID: 1, Kind: "exact_domain", Pattern: "x"}}, out)

	store.EXPECT().CreateTaskInterceptRule(int64(7), "block", "exact_domain", "example.com", "n", true).
		Return(db.AssetInterceptRule{ID: 2, Action: "block", Kind: "exact_domain", Pattern: "example.com"}, nil).Once()
	rule, err := s.CreateRule(t.Context(), 7, dto.TaskAssetInterceptRuleInput{
		Enabled: true, Kind: "exact_domain", Pattern: "  example.com  ", Note: "n",
	})
	require.NoError(t, err)
	require.Equal(t, int64(2), rule.ID)
	require.Equal(t, "block", rule.Action)
}

func TestNormalizeTaskAssetRule(t *testing.T) {
	rule, err := NormalizeTaskAssetRule(dto.TaskAssetInterceptRuleInput{Kind: "exact_domain", Pattern: " example.com "})
	require.NoError(t, err)
	require.Equal(t, "block", rule.Action)
	require.Equal(t, "example.com", rule.Pattern)

	_, err = NormalizeTaskAssetRule(dto.TaskAssetInterceptRuleInput{Action: "drop", Kind: "exact_domain", Pattern: "x"})
	require.EqualError(t, err, "action 必须是 block 或 allow")
	_, err = NormalizeTaskAssetRule(dto.TaskAssetInterceptRuleInput{Action: "allow", Kind: "unknown", Pattern: "x"})
	require.Error(t, err)
}
