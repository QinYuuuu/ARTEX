package tasks

import (
	"context"
	"errors"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	legacy "github.com/Autumn-27/artex/internal/compat/tasks"
	"github.com/stretchr/testify/require"
)

func llmRuntime() *legacy.Bindings {
	return &legacy.Bindings{
		GetFunc:              func(string) *dto.Task { return &dto.Task{ID: "7"} },
		ValidateProfilesFunc: func([]int64) error { return nil },
		ReplaceLLMFunc: func(_ context.Context, id string, ids []int64, active int64) (dto.TaskLLMUpdateResult, error) {
			return dto.TaskLLMUpdateResult{ID: id, LLMProfileIDs: ids, ReopenedIntents: 2}, nil
		},
		ResolveLLMFunc: func(string) (dto.TaskLLMRoles, error) {
			return dto.TaskLLMRoles{MainAgent: dto.TaskLLMResolution{Source: "global_profile", Available: true}}, nil
		},
	}
}

func TestUpdateLLMValidationAndMapping(t *testing.T) {
	runtime := llmRuntime()
	s := &service{runtime: *runtime}
	out, err := s.UpdateLLM(t.Context(), "7", dto.TaskLLMPatch{LLMProfileIDs: []int64{1}})
	require.NoError(t, err)
	require.Equal(t, []int64{1}, out.LLMProfileIDs)
	require.Equal(t, int64(2), out.ReopenedIntents)

	runtime.ValidateProfilesFunc = func([]int64) error { return errors.New("bad profile") }
	s.runtime = *runtime
	_, err = s.UpdateLLM(t.Context(), "7", dto.TaskLLMPatch{})
	require.EqualError(t, err, "bad profile")
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Invalid, app.Kind)

	runtime.ValidateProfilesFunc = func([]int64) error { return nil }
	runtime.ReplaceLLMFunc = func(context.Context, string, []int64, int64) (dto.TaskLLMUpdateResult, error) {
		return dto.TaskLLMUpdateResult{}, errors.New("replace failed")
	}
	s.runtime = *runtime
	_, err = s.UpdateLLM(t.Context(), "7", dto.TaskLLMPatch{})
	require.EqualError(t, err, "replace failed")
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Invalid, app.Kind)
}

func TestLLMResolution(t *testing.T) {
	s := &service{runtime: *llmRuntime()}
	out, err := s.LLMResolution(t.Context(), "7")
	require.NoError(t, err)
	require.Equal(t, "global_profile", out.MainAgent.Source)
	require.True(t, out.MainAgent.Available)
}
