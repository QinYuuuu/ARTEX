package tasks

import (
	"context"
	"fmt"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component/internal/llmprofile"
)

// Validate in chain order so the first invalid entry determines the error.
func (s *service) validateProfiles(ids []int64) error {
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			return apperrors.New(apperrors.Invalid, "LLM 配置 id 无效或重复")
		}
		seen[id] = true
		if !llmprofile.Ready(s.profiles, id) {
			return apperrors.New(apperrors.Invalid, fmt.Sprintf("LLM 配置 #%d 不存在或未设置 API Key", id))
		}
	}
	return nil
}

// UpdateLLM validates the profile ids, then replaces the task's ordered chain
// through the runtime owner so commit-then-publish ordering is preserved.
func (s *service) UpdateLLM(ctx context.Context, id string, patch dto.TaskLLMPatch) (dto.TaskLLMUpdateResult, error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return dto.TaskLLMUpdateResult{}, err
	}
	if err := s.validateProfiles(patch.LLMProfileIDs); err != nil {
		return dto.TaskLLMUpdateResult{}, err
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
