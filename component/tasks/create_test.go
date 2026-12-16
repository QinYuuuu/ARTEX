package tasks

import (
	"testing"

	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestCreateSubmitsOnceAndReturnsFinalSnapshot(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	s := &service{registry: registry}
	in := dto.TaskCreate{
		Description: "description", Goal: "goal", SeedFirstIntent: new(true),
		SourceTaskIDs: []string{"9", "007"}, CompanyIDs: []int64{3, 1},
		TimeoutSeconds: 300, PlanHeartbeatSeconds: 600, CoverageEnabled: new(false),
		InterceptRules: []dto.TaskAssetInterceptRuleInput{
			{Enabled: true, Action: "block", Kind: "exact_domain", Pattern: "example.com", Note: "first"},
			{Enabled: false, Action: "allow", Kind: "exact_domain", Pattern: "example.org"},
		},
	}
	registry.EXPECT().Exists("9").Return(true).Once()
	registry.EXPECT().Exists("7").Return(true).Once()
	registry.EXPECT().CreateAndLaunch(dto.TaskCreation{
		Description: in.Description, Goal: in.Goal, SeedFirstIntent: true,
		Options: dto.TaskCreateOptions{
			SourceTaskIDs: []int64{9, 7}, CompanyIDs: []int64{3, 1},
			TimeoutSeconds: 300, PlanHeartbeatSeconds: 600, CoverageEnabled: new(false),
			InterceptRules: in.InterceptRules,
		},
	}).Return(taskruntime.TaskSnapshot{
		Info: dto.TaskInfo{ID: "7"}, Lifecycle: taskruntime.LifecycleSnapshot{Queued: true}, Status: "queued",
	}, nil).Once()
	out, err := s.Create(t.Context(), in)
	require.NoError(t, err)
	require.True(t, out.Queued)
	require.Equal(t, "queued", out.Status)
}
