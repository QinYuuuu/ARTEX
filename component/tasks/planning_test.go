package tasks

import (
	"testing"

	mockruntime "github.com/Autumn-27/artex/_mocks/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/require"
)

func TestPrepareGoalMessages(t *testing.T) {
	runtime := mockruntime.NewMockLegacyTaskRuntime(t)
	registry := registryWithTask(t, "7")
	runtime.EXPECT().BeginOperation("7").Return(nil, false).Times(3)
	s := &service{runtime: runtime, registry: registry}
	for action, want := range map[string]string{
		"add": "任务正在删除,无法新增目标", "edit": "任务正在删除,无法修改目标", "delete": "任务正在删除,无法删除目标",
	} {
		_, err := s.PrepareGoal(t.Context(), "7", action)
		require.EqualError(t, err, want)
		var app *apperrors.Error
		require.ErrorAs(t, err, &app)
		require.Equal(t, apperrors.Conflict, app.Kind)
	}
}

func TestGoalValidation(t *testing.T) {
	runtime := mockruntime.NewMockLegacyTaskRuntime(t)
	s := &service{runtime: runtime}
	_, err := s.AddGoal(t.Context(), "7", dto.GoalInput{Text: "  "})
	require.EqualError(t, err, "目标内容不能为空")
	_, err = s.EditGoal(t.Context(), "7", 1, dto.GoalInput{Text: "  "})
	require.EqualError(t, err, "目标内容不能为空")
	runtime.EXPECT().AddGoal("7", "goal", "authz").Return(dto.Goal{ID: "1", Text: "goal", VulnClass: "authz", Origin: "human"}, nil).Once()
	out, err := s.AddGoal(t.Context(), "7", dto.GoalInput{Text: " goal ", VulnClass: " authz "})
	require.NoError(t, err)
	require.Equal(t, "goal", out.Text)
	require.Equal(t, "authz", out.VulnClass)
}
