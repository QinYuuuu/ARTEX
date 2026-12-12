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
		ControlTaskFunc: func(string, string) (dto.TaskControlResult, error) { return dto.TaskControlResult{}, nil },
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
	other.ControlTaskFunc = func(id, action string) (dto.TaskControlResult, error) {
		return dto.TaskControlResult{ID: id, Paused: action == "pause"}, nil
	}
	releaseOther, err := Register(second, other)
	require.NoError(t, err)
	t.Cleanup(releaseOther)
	one, err := Get(first)
	require.NoError(t, err)
	result, err := one.ControlTask("7", "pause")
	require.NoError(t, err)
	require.Zero(t, result)
	two, err := Get(second)
	require.NoError(t, err)
	result, err = two.ControlTask("7", "pause")
	require.NoError(t, err)
	require.Equal(t, dto.TaskControlResult{ID: "7", Paused: true}, result)
	release()
	_, err = Get(first)
	require.ErrorContains(t, err, "not initialized")
	releaseNew, err := Register(first, other)
	require.NoError(t, err)
	t.Cleanup(releaseNew)
	release() // stale release must not remove a replacement registration
	one, err = Get(first)
	require.NoError(t, err)
	result, err = one.ControlTask("7", "pause")
	require.NoError(t, err)
	require.Equal(t, dto.TaskControlResult{ID: "7", Paused: true}, result)
}
