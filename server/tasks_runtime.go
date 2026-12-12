package server

import (
	"context"
	"log"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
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
		RunTaskFunc: func(id string) {
			if t, ok := s.m.Task(id); ok {
				s.engine.Run(s.ctx, t)
			}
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
		ListGoalsFunc:         s.listGoalsBinding,
		AddGoalFunc:           s.addGoalBinding,
		EditGoalFunc:          s.editGoalBinding,
		DeleteGoalFunc:        s.deleteGoalBinding,
		ReplaceLLMFunc:        s.replaceLLMBinding,
		ResolveLLMFunc:        s.resolveLLMBinding,
	}
}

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
