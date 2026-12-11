package tasks

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

// UpdateLLM validates the profile ids, then replaces the task's ordered chain
// through the runtime owner so commit-then-publish ordering is preserved.
func (s *service) UpdateLLM(ctx context.Context, id string, patch dto.TaskLLMPatch) (dto.TaskLLMUpdateResult, error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return dto.TaskLLMUpdateResult{}, err
	}
	if err := s.runtime.ValidateProfiles(patch.LLMProfileIDs); err != nil {
		return dto.TaskLLMUpdateResult{}, apperrors.New(apperrors.Invalid, err.Error())
	}
	active := int64(0)
	if patch.ActiveLLMProfileID != nil {
		active = *patch.ActiveLLMProfileID
	}
	out, err := s.runtime.ReplaceLLM(ctx, id, patch.LLMProfileIDs, active)
	if err != nil {
		return dto.TaskLLMUpdateResult{}, apperrors.New(apperrors.Invalid, err.Error())
	}
	return out, nil
}

// LLMResolution reports the provider resolved for each task role.
func (s *service) LLMResolution(ctx context.Context, id string) (dto.TaskLLMRoles, error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return dto.TaskLLMRoles{}, err
	}
	return s.runtime.ResolveLLM(id)
}
