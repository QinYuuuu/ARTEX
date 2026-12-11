package server

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

func (s *Server) replaceLLMBinding(_ context.Context, id string, ids []int64, active int64) (dto.TaskLLMUpdateResult, error) {
	t, ok := s.m.Task(id)
	if !ok {
		return dto.TaskLLMUpdateResult{}, apperrors.New(apperrors.NotFound, "task not found")
	}
	before := t.llmStateSnapshot()
	reopened, err := s.m.ReplaceTaskLLMProfiles(t.ID, ids, active)
	if err != nil {
		return dto.TaskLLMUpdateResult{}, err
	}
	// Profile edits affect only subsequent LLM calls. Existing in-flight calls
	// retain their provider. Concurrency reconciliation treats ActiveLLMCalls as a
	// live slot and postpones an unavailable task's pause/queue transition until
	// the call returns; a nudge lets an idle running task resume promptly.
	t.Notify()
	s.m.cron.Reconcile(s.ctx, s.reconcileConcurrency)
	llmState := t.llmStateSnapshot()
	out := dto.TaskLLMUpdateResult{
		ID:                 t.ID,
		LLMProfileIDs:      llmState.ProfileIDs,
		ActiveLLMProfileID: llmState.ActiveID,
		LLMFailoverState:   llmState.FailoverState,
		ReopenedIntents:    reopened,
	}
	if !sameOptionalID(before.ActiveID, llmState.ActiveID) {
		event := activityDTO(s.emitManualTaskLLMSwitch(t, before.ActiveID, llmState.ActiveID))
		out.SwitchEvent = &event
	}
	return out, nil
}

func (s *Server) resolveLLMBinding(id string) (dto.TaskLLMRoles, error) {
	t, ok := s.m.Task(id)
	if !ok {
		return dto.TaskLLMRoles{}, apperrors.New(apperrors.NotFound, "task not found")
	}
	var out dto.TaskLLMRoles
	for _, role := range []struct {
		agentKey string
		assign   func(dto.TaskLLMResolution)
	}{
		{"mainagent", func(v dto.TaskLLMResolution) { out.MainAgent = v }},
		{"planner", func(v dto.TaskLLMResolution) { out.Planner = v }},
		{"worker", func(v dto.TaskLLMResolution) { out.Worker = v }},
	} {
		resolved, err := s.resolveTaskRoleLLM(t, role.agentKey)
		if err != nil {
			return dto.TaskLLMRoles{}, err
		}
		role.assign(dto.TaskLLMResolution{
			ProfileID: resolved.ProfileID, Name: resolved.Name, Format: resolved.Format,
			Model: resolved.Model, Source: resolved.Source, Available: resolved.Available, Reason: resolved.Reason,
		})
	}
	return out, nil
}
