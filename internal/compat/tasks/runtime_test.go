package tasks

import (
	"context"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func bindings() Bindings {
	return Bindings{
		ActiveIDFunc:          func() string { return "7" },
		SetActiveFunc:         func(string) bool { return false },
		TaskQueuedFunc:        func(string) (bool, bool) { return false, false },
		RunTaskFunc:           func(string) {},
		ResolveReportTaskFunc: func(string) (dto.TaskReportSource, bool) { return dto.TaskReportSource{}, false },
		ResolveAuditTaskFunc:  func(string) (AuditTask, bool) { return nil, false },
		ListFunc:              func() []dto.Task { return nil },
		GetFunc:               func(string) *dto.Task { return nil },
		LastActivityFunc:      func(string) int64 { return 0 },
		UpdateMetadataFunc:    func(string, dto.TaskMetadataPatch) (*dto.Task, error) { return nil, nil },
		ValidateProfilesFunc:  func([]int64) error { return nil },
		TaskExistsFunc:        func(string) bool { return false },
		CreateTaskFunc:        func(context.Context, dto.TaskCreate) (dto.Task, error) { return dto.Task{}, nil },
		DeleteTaskFunc: func(context.Context, string, dto.TaskDeleteOptions) (dto.TaskDeleteResult, error) {
			return dto.TaskDeleteResult{}, nil
		},
		SetTaskCategoryFunc: func(context.Context, string, *int64) (*dto.TaskCategory, error) { return nil, nil },
		SetTasksCategoryFunc: func(context.Context, []string, *int64) (map[string]bool, *dto.TaskCategory, error) {
			return nil, nil, nil
		},
		BeginOperationFunc: func(string) (func(), bool) { return func() {}, true },
		ControlTaskFunc:    func(string, string) (dto.TaskControlResult, error) { return dto.TaskControlResult{}, nil },
		ControlIntentFunc: func(context.Context, string, int64, string, string, string) (dto.IntentControlResult, error) {
			return dto.IntentControlResult{}, nil
		},
		RerunIntentFunc: func(context.Context, string, int64) (dto.IntentRerunResult, error) {
			return dto.IntentRerunResult{}, nil
		},
		RerunBlockedFunc: func(context.Context, string) (dto.IntentRerunResult, error) { return dto.IntentRerunResult{}, nil },
		SendWorkerMessageFunc: func(context.Context, string, int64, string, string) (dto.WorkerMessageResult, error) {
			return dto.WorkerMessageResult{}, nil
		},
		TaskWorkFunc:   func(string) (dto.TaskWorkContext, bool) { return dto.TaskWorkContext{}, false },
		NotifyTaskFunc: func(string) {},
		ListGoalsFunc:  func(string) ([]dto.Goal, error) { return nil, nil },
		AddGoalFunc:    func(string, string, string) (dto.Goal, error) { return dto.Goal{}, nil },
		EditGoalFunc:   func(string, int64, string, string) (dto.Goal, error) { return dto.Goal{}, nil },
		DeleteGoalFunc: func(string, int64) error { return nil },
		ListConstraintsFunc: func(string) ([]dto.Constraint, error) {
			return nil, nil
		},
		AddConstraintFunc: func(string, string, string) (dto.Constraint, error) {
			return dto.Constraint{}, nil
		},
		EditConstraintFunc: func(string, int64, string, string) (dto.Constraint, error) {
			return dto.Constraint{}, nil
		},
		DeleteConstraintFunc: func(string, int64) error { return nil },
		ReplaceLLMFunc: func(context.Context, string, []int64, int64) (dto.TaskLLMUpdateResult, error) {
			return dto.TaskLLMUpdateResult{}, nil
		},
		ResolveLLMFunc: func(string) (dto.TaskLLMRoles, error) { return dto.TaskLLMRoles{}, nil },
	}
}

func TestBindingLifecycleAndIsolation(t *testing.T) {
	first, second := &config.Config{RuntimeID: t.Name() + "1"}, &config.Config{RuntimeID: t.Name() + "2"}
	for _, cfg := range []*config.Config{nil, {}} {
		_, err := Get(cfg)
		require.Error(t, err)
		_, err = Register(cfg, bindings())
		require.Error(t, err)
	}
	_, err := Register(first, Bindings{})
	require.Error(t, err)
	release, err := Register(first, bindings())
	require.NoError(t, err)
	t.Cleanup(release)
	_, err = Register(first, bindings())
	require.ErrorContains(t, err, "already registered")
	other := bindings()
	other.ActiveIDFunc = func() string { return "8" }
	releaseOther, err := Register(second, other)
	require.NoError(t, err)
	t.Cleanup(releaseOther)
	one, err := Get(first)
	require.NoError(t, err)
	require.Equal(t, "7", one.ActiveID())
	two, err := Get(second)
	require.NoError(t, err)
	require.Equal(t, "8", two.ActiveID())
	release()
	_, err = Get(first)
	require.ErrorContains(t, err, "not initialized")
	releaseNew, err := Register(first, other)
	require.NoError(t, err)
	t.Cleanup(releaseNew)
	release() // stale release must not remove a replacement registration
	one, err = Get(first)
	require.NoError(t, err)
	require.Equal(t, "8", one.ActiveID())
}
