package server

import (
	"context"
	"log"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/guard"
	legacy "github.com/Autumn-27/artex/internal/compat/tasks"
)

func (s *Server) tasksRuntime() legacy.Bindings {
	snapshot := func(t *Task) *dto.Task {
		if t == nil {
			return nil
		}
		out := taskDTO(t, s.resolvedTaskStatus(t))
		return &out
	}
	return legacy.Bindings{
		ResolveAuditTaskFunc: func(id string) (legacy.AuditTask, bool) {
			t := s.m.ResolveTask(id)
			if t == nil {
				return nil, false
			}
			return taskAudit{guard: t.Guard}, true
		},
		ResolveReportTaskFunc: func(id string) (dto.TaskReportSource, bool) {
			t := s.m.ResolveTask(id)
			if t == nil {
				return dto.TaskReportSource{}, false
			}
			return dto.TaskReportSource{Description: t.Description, Goal: t.Goal, ExplorationID: t.Store.ID()}, true
		},
		SetActiveFunc: s.m.SetActive,
		TaskQueuedFunc: func(id string) (bool, bool) {
			t, ok := s.m.Task(id)
			if !ok {
				return false, false
			}
			return t.lifecycleSnapshot().Queued, true
		},
		RunTaskFunc: func(id string) {
			if t, ok := s.m.Task(id); ok {
				s.engine.Run(s.ctx, t)
			}
		},
		ActiveIDFunc: func() string {
			if t := s.m.ActiveTask(); t != nil {
				return t.ID
			}
			return ""
		},
		ListFunc: func() []dto.Task {
			list := s.m.List()
			out := make([]dto.Task, 0, len(list))
			for _, t := range list {
				out = append(out, *snapshot(t))
			}
			return out
		},
		GetFunc:          func(id string) *dto.Task { t, _ := s.m.Task(id); return snapshot(t) },
		LastActivityFunc: func(id string) int64 { return s.engine.LastActivity(id) },
		UpdateMetadataFunc: func(id string, patch dto.TaskMetadataPatch) (*dto.Task, error) {
			t, err := s.m.UpdateTaskMetadata(id, db.TaskPatch{Name: patch.Name, Pinned: patch.Pinned})
			if err != nil {
				return nil, err
			}
			return snapshot(t), nil
		},
		ValidateProfilesFunc: func(ids []int64) error { return s.validateTaskProfileIDs(ids) },
		TaskExistsFunc: func(id string) bool {
			_, ok := s.m.Task(id)
			return ok
		},
		CreateTaskFunc: func(_ context.Context, in dto.TaskCreate) (dto.Task, error) {
			t, err := s.m.CreateTaskWithOptions(in.Description, in.Goal, db.TaskCreateOptions{
				Name:                 in.Name,
				CategoryID:           in.CategoryID,
				SourceTaskIDs:        parseTaskIDStrings(in.SourceTaskIDs),
				CompanyIDs:           in.CompanyIDs,
				LLMProfileIDs:        in.LLMProfileIDs,
				TimeoutSeconds:       in.TimeoutSeconds,
				PlanHeartbeatSeconds: in.PlanHeartbeatSeconds,
				CoverageEnabled:      in.CoverageEnabled,
				InterceptRules:       taskInterceptRuleInputs(in.InterceptRules),
			})
			if err != nil {
				return dto.Task{}, err
			}
			log.Printf("[task] 新建任务 #%s «%s» 目标: %s", t.ID, in.Description, in.Goal)
			s.launchTask(t, in.Description+" "+in.Goal, in.SeedFirstIntent != nil && *in.SeedFirstIntent)
			return taskDTO(t, s.resolvedTaskStatus(t)), nil
		},
		DeleteTaskFunc: func(ctx context.Context, id string, opts dto.TaskDeleteOptions) (dto.TaskDeleteResult, error) {
			result, err := s.deleteTaskCore(ctx, id, DeleteTaskOptions{
				DeleteAssets:     opts.DeleteAssets,
				DeleteTraffic:    opts.DeleteTraffic,
				DeleteFiles:      opts.DeleteFiles,
				DeleteFindings:   opts.DeleteFindings,
				DeleteLLMRecords: opts.DeleteLLMRecords,
			})
			if err != nil {
				return dto.TaskDeleteResult{}, err
			}
			return dto.TaskDeleteResult{
				Deleted:           result.Deleted,
				AssetsDeleted:     result.AssetsDeleted,
				AssetsDetached:    result.AssetsDetached,
				TrafficDeleted:    result.TrafficDeleted,
				FilesDeleted:      result.FilesDeleted,
				FindingsDeleted:   result.FindingsDeleted,
				LLMRecordsDeleted: result.LLMRecordsDeleted,
				CleanupWarning:    result.CleanupWarning,
			}, nil
		},
		SetTaskCategoryFunc: func(ctx context.Context, id string, categoryID *int64) (*dto.TaskCategory, error) {
			category, err := s.m.SetTaskCategory(ctx, id, categoryID)
			if err != nil {
				return nil, err
			}
			return taskCategoryDTO(category), nil
		},
		SetTasksCategoryFunc: func(ctx context.Context, ids []string, categoryID *int64) (map[string]bool, *dto.TaskCategory, error) {
			updated, category, err := s.m.SetTasksCategory(ctx, ids, categoryID)
			if err != nil {
				return nil, nil, err
			}
			return updated, taskCategoryDTO(category), nil
		},
		BeginOperationFunc: func(id string) (func(), bool) {
			if !s.engine.beginTaskOperation(id) {
				return nil, false
			}
			return func() { s.engine.decInflight(id) }, true
		},
		ControlTaskFunc:       s.controlTaskCore,
		ControlIntentFunc:     s.controlIntentCore,
		RerunIntentFunc:       s.rerunIntentCore,
		RerunBlockedFunc:      s.rerunBlockedCore,
		SendWorkerMessageFunc: s.sendWorkerMessageCore,
		TaskWorkFunc: func(id string) (dto.TaskWorkContext, bool) {
			t, ok := s.m.Task(id)
			if !ok {
				return dto.TaskWorkContext{}, false
			}
			taskID, _ := strconv.ParseInt(t.ID, 10, 64)
			return dto.TaskWorkContext{
				ID: taskID, ExplorationID: t.ExpID, CoverageEnabled: t.CoverageEnabled,
				AssetsReady: s.m.Assets() != nil,
			}, true
		},
		NotifyTaskFunc: func(id string) {
			if t, ok := s.m.Task(id); ok {
				t.Notify()
			}
		},
		ListGoalsFunc:        s.listGoalsBinding,
		AddGoalFunc:          s.addGoalBinding,
		EditGoalFunc:         s.editGoalBinding,
		DeleteGoalFunc:       s.deleteGoalBinding,
		ListConstraintsFunc:  s.listConstraintsBinding,
		AddConstraintFunc:    s.addConstraintBinding,
		EditConstraintFunc:   s.editConstraintBinding,
		DeleteConstraintFunc: s.deleteConstraintBinding,
		ReplaceLLMFunc:       s.replaceLLMBinding,
		ResolveLLMFunc:       s.resolveLLMBinding,
	}
}

type taskAudit struct{ guard *guard.Guard }

func (a taskAudit) Audit() []dto.TaskAuditEntry {
	entries := a.guard.Audit()
	out := make([]dto.TaskAuditEntry, len(entries))
	for i, entry := range entries {
		out[i] = dto.TaskAuditEntry{
			TS: entry.TS, Tool: entry.Tool, Action: entry.Action,
			Reason: entry.Reason, Command: entry.Command,
		}
	}
	return out
}

func (a taskAudit) Attributions() map[string]int { return a.guard.Attributions() }

func parseTaskIDStrings(in []string) []int64 {
	if len(in) == 0 {
		return nil
	}
	out := make([]int64, 0, len(in))
	for _, raw := range in {
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil {
			out = append(out, id)
		}
	}
	return out
}

func taskInterceptRuleInputs(in []dto.TaskAssetInterceptRuleInput) []db.TaskInterceptRuleInput {
	if len(in) == 0 {
		return nil
	}
	out := make([]db.TaskInterceptRuleInput, 0, len(in))
	for _, rule := range in {
		out = append(out, db.TaskInterceptRuleInput{
			Enabled: rule.Enabled,
			Action:  rule.Action,
			Kind:    rule.Kind,
			Pattern: rule.Pattern,
			Note:    rule.Note,
		})
	}
	return out
}

func taskCategoryDTO(category *db.TaskCategory) *dto.TaskCategory {
	if category == nil {
		return nil
	}
	return &dto.TaskCategory{
		ID:        category.ID,
		Name:      category.Name,
		TaskCount: category.TaskCount,
		CreatedAt: category.CreatedAt,
		UpdatedAt: category.UpdatedAt,
	}
}
