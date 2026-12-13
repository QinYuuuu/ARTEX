package agentconfigs

import (
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"strconv"
)

func promptVarsDTO(in []db.PromptVar) []dto.PromptVar {
	if in == nil {
		return nil
	}
	out := make([]dto.PromptVar, len(in))
	for i, v := range in {
		out[i] = dto.PromptVar(v)
	}
	return out
}
func promptVersionsDTO(in []db.PromptVersion) []dto.PromptVersion {
	if in == nil {
		return nil
	}
	out := make([]dto.PromptVersion, len(in))
	for i, v := range in {
		out[i] = dto.PromptVersion(v)
	}
	return out
}

func agentDTO(a *db.Agent) dto.Agent {
	return dto.Agent{
		ID:                 strconv.FormatInt(a.ID, 10),
		Key:                a.Key,
		Name:               a.Name,
		Description:        a.Description,
		Role:               a.Role,
		Builtin:            a.Builtin,
		Enabled:            a.Enabled,
		MaxTurns:           a.MaxTurns,
		RunSecs:            a.RunSecs,
		WebSearch:          a.WebSearch,
		InteractiveShell:   a.InteractiveShell,
		LLMProfileID:       a.LLMProfileID,
		TriggerRunMode:     a.TriggerRunMode,
		TriggerMergeMode:   a.TriggerMergeMode,
		TriggerMaxParallel: a.TriggerMaxParallel,
	}
}

func agentDTOs(in []*db.Agent) []dto.Agent {
	out := make([]dto.Agent, 0, len(in))
	for _, a := range in {
		out = append(out, agentDTO(a))
	}
	return out
}
