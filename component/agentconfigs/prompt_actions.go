package agentconfigs

import (
	"context"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

func (s *service) SavePrompt(ctx context.Context, a dto.AgentTarget, in dto.AgentPromptInput) (int, error) {
	vars, _ := s.store.PromptVars(a.ID)
	if bad := validateTemplate(in.Template, withGlobalVars(vars)); bad != "" {
		return 0, apperrors.New(apperrors.Invalid, bad)
	}
	return s.store.SavePrompt(a.ID, in.Template, in.Note, "ui")
}

func (s *service) ResetPrompt(ctx context.Context, a dto.AgentTarget) (int, error) {
	tmpl, has := agent.BuiltinPromptSeeds()[a.Key]
	if !has {
		return 0, apperrors.New(apperrors.Invalid, "该 agent 无内置默认提示词，无法恢复")
	}
	return s.store.ResetPromptToDefault(a.ID, tmpl)
}

func (s *service) PromptVersions(ctx context.Context, a dto.AgentTarget) ([]dto.PromptVersion, error) {
	versions, err := s.store.ListPromptVersions(a.ID)
	return promptVersionsDTO(versions), err
}

func (s *service) PromptVars(ctx context.Context, a dto.AgentTarget) ([]dto.PromptVar, error) {
	vars, err := s.store.PromptVars(a.ID)
	if err != nil {
		return nil, err
	}
	return promptVarsDTO(withGlobalVars(vars)), nil
}

func (s *service) PreviewPrompt(ctx context.Context, a dto.AgentTarget, in dto.AgentPreviewInput) dto.AgentPreview {
	vars, _ := s.store.PromptVars(a.ID)
	if in.Template == "" {
		in.Template, _ = s.store.CurrentPrompt(a.ID)
	}
	rendered, err := renderPrompt(in.Template, withGlobalVars(vars), in.Sample)
	if err != nil {
		return dto.AgentPreview{Error: err.Error()}
	}
	return dto.AgentPreview{Rendered: rendered}
}
