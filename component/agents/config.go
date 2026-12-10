package agents

import (
	"context"
	"strings"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

// SaveConfig preserves ordered, individually committed writes. A later failure
// leaves earlier writes intact and does not publish a runtime refresh.
func (s *service) SaveConfig(ctx context.Context, a dto.AgentTarget, in dto.AgentConfigPatch) error {
	if in.ProfilePresent {
		if in.LLMProfileID != nil {
			p, err := s.store.ProfileByID(*in.LLMProfileID)
			if err != nil || p == nil || strings.TrimSpace(p.APIKey) == "" {
				return apperrors.New(apperrors.Invalid, "指定的 LLM 配置不存在或无效")
			}
		}
		if err := s.store.SetAgentLLMProfile(a.Key, in.LLMProfileID); err != nil {
			return err
		}
	}
	if in.MaxTurns != nil {
		if err := s.store.SetAgentMaxTurns(a.Key, max(0, *in.MaxTurns)); err != nil {
			return err
		}
	}
	if in.RunSeconds != nil {
		if err := s.store.SetAgentRunSeconds(a.Key, max(0, *in.RunSeconds)); err != nil {
			return err
		}
	}
	if in.WebSearch != nil {
		if err := s.store.SetAgentWebSearch(a.Key, *in.WebSearch); err != nil {
			return err
		}
	}
	if in.InteractiveShell != nil {
		if err := s.store.SetAgentInteractiveShell(a.Key, *in.InteractiveShell); err != nil {
			return err
		}
	}
	if in.TriggerRunMode != nil || in.TriggerMergeMode != nil || in.TriggerMaxParallel != nil {
		runMode, mergeMode, maxParallel := a.TriggerRunMode, a.TriggerMergeMode, a.TriggerMaxParallel
		if in.TriggerRunMode != nil {
			runMode = *in.TriggerRunMode
		}
		if in.TriggerMergeMode != nil {
			mergeMode = *in.TriggerMergeMode
		}
		if in.TriggerMaxParallel != nil {
			maxParallel = *in.TriggerMaxParallel
		}
		switch runMode {
		case "serial", "parallel":
		default:
			runMode = "serial"
		}
		switch mergeMode {
		case "by_task", "all", "none":
		default:
			mergeMode = "by_task"
		}
		if err := s.store.SetAgentTriggerBehavior(a.Key, runMode, mergeMode, max(0, maxParallel)); err != nil {
			return err
		}
	}
	if in.ProfilePresent {
		s.runtime.InvalidateProfiles()
	}
	s.runtime.RefreshAgents()
	return nil
}

func (s *service) SaveWrapup(ctx context.Context, a dto.AgentTarget, in dto.AgentWrapupInput) error {
	if err := s.store.SetAgentWrapupPrompt(a.Key, in.Prompt); err != nil {
		return err
	}
	if in.MaxTurns != nil {
		return s.store.SetAgentWrapupMaxTurns(a.Key, max(0, *in.MaxTurns))
	}
	return nil
}

func (s *service) ResetWrapup(ctx context.Context, a dto.AgentTarget) (dto.AgentWrapupDefaults, error) {
	if err := s.store.SetAgentWrapupPrompt(a.Key, ""); err != nil {
		return dto.AgentWrapupDefaults{}, err
	}
	if err := s.store.SetAgentWrapupMaxTurns(a.Key, 0); err != nil {
		return dto.AgentWrapupDefaults{}, err
	}
	return dto.AgentWrapupDefaults{Prompt: agent.WrapupDefault(a.Key), MaxTurns: agent.WrapupTurnsDefault(a.Key)}, nil
}

func (s *service) SaveTaskTimeoutWrapup(ctx context.Context, a dto.AgentTarget, in dto.AgentWrapupInput) error {
	turns := a.TaskTimeoutWrapupMaxTurns
	if in.MaxTurns != nil {
		turns = max(0, *in.MaxTurns)
	}
	return s.store.SetAgentTaskTimeoutWrapup(a.Key, in.Prompt, turns)
}

func (s *service) ResetTaskTimeoutWrapup(ctx context.Context, a dto.AgentTarget) (dto.AgentWrapupDefaults, error) {
	if err := s.store.SetAgentTaskTimeoutWrapup(a.Key, "", 0); err != nil {
		return dto.AgentWrapupDefaults{}, err
	}
	return dto.AgentWrapupDefaults{Prompt: agent.TaskTimeoutWrapupDefault(a.Key), MaxTurns: agent.WrapupTurnsDefault(a.Key)}, nil
}
