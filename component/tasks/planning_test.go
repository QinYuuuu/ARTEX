package tasks

import (
	"fmt"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	legacy "github.com/Autumn-27/artex/internal/compat/tasks"
	"github.com/stretchr/testify/require"
)

func planningRuntime() *legacy.Bindings {
	return &legacy.Bindings{
		GetFunc: func(string) *dto.Task { return &dto.Task{ID: "7"} },
		BeginOperationFunc: func(string) (func(), bool) {
			return func() {}, true
		},
		ListGoalsFunc: func(string) ([]dto.Goal, error) { return []dto.Goal{{ID: "1", Text: "g"}}, nil },
		AddGoalFunc: func(id, text, vulnclass string) (dto.Goal, error) {
			return dto.Goal{ID: "1", Text: text, VulnClass: vulnclass, Origin: "human"}, nil
		},
		EditGoalFunc: func(_ string, gid int64, text, vulnclass string) (dto.Goal, error) {
			return dto.Goal{ID: formatInt(gid), Text: text, VulnClass: vulnclass}, nil
		},
		DeleteGoalFunc: func(string, int64) error { return nil },
		ListConstraintsFunc: func(string) ([]dto.Constraint, error) {
			return []dto.Constraint{{ID: "1", Kind: "allow", Text: "c"}}, nil
		},
		AddConstraintFunc: func(_ string, kind, text string) (dto.Constraint, error) {
			return dto.Constraint{ID: "1", Kind: kind, Text: text, Origin: "human"}, nil
		},
		EditConstraintFunc: func(_ string, cid int64, kind, text string) (dto.Constraint, error) {
			return dto.Constraint{ID: formatInt(cid), Kind: kind, Text: text}, nil
		},
		DeleteConstraintFunc: func(string, int64) error { return nil },
	}
}

func TestPrepareGoalMessages(t *testing.T) {
	runtime := planningRuntime()
	s := &service{runtime: *runtime}
	for action, want := range map[string]string{
		"add": "任务正在删除,无法新增目标", "edit": "任务正在删除,无法修改目标", "delete": "任务正在删除,无法删除目标",
	} {
		runtime.BeginOperationFunc = func(string) (func(), bool) { return nil, false }
		s.runtime = *runtime
		_, err := s.PrepareGoal(t.Context(), "7", action)
		require.EqualError(t, err, want)
		var app *apperrors.Error
		require.ErrorAs(t, err, &app)
		require.Equal(t, apperrors.Conflict, app.Kind)
	}
}

func TestGoalAndConstraintValidation(t *testing.T) {
	s := &service{runtime: *planningRuntime()}
	_, err := s.AddGoal(t.Context(), "7", dto.GoalInput{Text: "  "})
	require.EqualError(t, err, "目标内容不能为空")
	_, err = s.EditGoal(t.Context(), "7", 1, dto.GoalInput{Text: "  "})
	require.EqualError(t, err, "目标内容不能为空")
	out, err := s.AddGoal(t.Context(), "7", dto.GoalInput{Text: " goal ", VulnClass: " authz "})
	require.NoError(t, err)
	require.Equal(t, "goal", out.Text)
	require.Equal(t, "authz", out.VulnClass)

	_, err = s.AddConstraint(t.Context(), "7", dto.ConstraintInput{Text: " ", Kind: "allow"})
	require.EqualError(t, err, "约束内容不能为空")
	_, err = s.AddConstraint(t.Context(), "7", dto.ConstraintInput{Text: "c", Kind: "maybe"})
	require.EqualError(t, err, "kind 必须是 allow 或 deny")
	c, err := s.AddConstraint(t.Context(), "7", dto.ConstraintInput{Text: " c ", Kind: " ALLOW "})
	require.NoError(t, err)
	require.Equal(t, "allow", c.Kind)
	require.Equal(t, "c", c.Text)
}

func formatInt(v int64) string {
	return fmt.Sprint(v)
}
