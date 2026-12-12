package server

import (
	"context"
	"log"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	taskscomponent "github.com/Autumn-27/artex/component/tasks"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

func (s *Server) taskExecution(ctx context.Context) taskruntime.Execution {
	return taskruntime.Execution{
		Context:     ctx,
		Runner:      s.engine,
		Storage:     s.m.taskStorage(),
		Admission:   s.taskAdmission(),
		Engine:      taskEngineControl{s: s},
		Scheduler:   taskScheduler{s: s},
		BeginDelete: s.beginTaskDelete,
		AbortDelete: s.abortTaskDelete,
		Drain:       s.taskDrain(),
		EvictAgents: s.evictTaskAgents,
	}
}

func (e *Engine) RunHandle(ctx context.Context, h taskruntime.Handle) {
	e.Run(ctx, taskHandle(h))
}

func (s *Server) evictTaskAgents(id string) {
	s.taskAgentMu.Lock()
	delete(s.taskAgents, id)
	s.taskAgentMu.Unlock()
}

func (s *Server) taskDrain() taskruntime.Drain {
	return taskruntime.Drain{
		CancelChat: func(id string) { s.cancelTaskChat(id, agent.AbortTaskDeleted) },
		PauseChat:  func(id string) { s.cancelTaskChat(id, agent.AbortChatPausedWithTask) },
		WaitIdle:   s.waitTaskQuiescent,
		SideQuestions: func(ctx context.Context, id string) error {
			if s.sideMaintenance == nil {
				return nil
			}
			return s.sideMaintenance.DrainTask(ctx, id)
		},
	}
}

func (s *Server) taskAdmission() taskruntime.Admission {
	return taskruntime.Admission{
		Prepare: func(h taskruntime.Handle, text string, first bool) {
			task := taskHandle(h)
			s.seed(task, text)
			if first {
				s.seedFirstIntent(task)
			}
		},
		Admit: func(h taskruntime.Handle, mode string) (bool, error) {
			return s.admitTask(taskHandle(h), mode)
		},
		ResumePaused: func(h taskruntime.Handle) (bool, error) {
			return s.admitPausedTask(taskHandle(h))
		},
	}
}

// BeginOperation reserves an in-flight slot until the caller releases it.
func (e *Engine) BeginOperation(id string) (func(), bool) {
	if !e.beginTaskOperation(id) {
		return nil, false
	}
	return func() { e.decInflight(id) }, true
}

// taskStorage adapts committed rows to the current live task implementation.
// Only the registry publishes or removes handles.
type taskStorage struct {
	tasks       db.TaskStore
	pg          *db.DB
	interceptor component.InterceptPolicy
	cfg         *config.Config
	dir         string
	manager     *Manager
}

func (m *Manager) taskStorage() taskStorage {
	return taskStorage{tasks: m.taskStore, pg: m.pg, interceptor: m.interceptor, cfg: m.resourceConfig, dir: m.dir, manager: m}
}

// ApplyPause keeps the existing commit-then-publish ordering in the manager.
func (store taskStorage) ApplyPause(id string) error {
	return store.manager.ApplyTaskPause(id)
}

func (store taskStorage) Insert(in dto.TaskCreate) (taskruntime.Handle, error) {
	return store.insert(in.Description, in.Goal, db.TaskCreateOptions{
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
}

func (store taskStorage) insert(description, goal string, opts db.TaskCreateOptions) (taskruntime.Handle, error) {
	row, err := store.tasks.CreateTaskWithOptions(description, goal, opts)
	if err != nil {
		return nil, err
	}
	return taskFromPG(row, store.pg.Exploration(row.ExplorationID), store.interceptor), nil
}

func (store taskStorage) Delete(id string, opts dto.TaskDeleteOptions) (dto.TaskDeleteResult, error) {
	operation, err := taskscomponent.NewDeletion(store.cfg, store.dir)
	if err != nil {
		return dto.TaskDeleteResult{Deleted: id}, err
	}
	return operation.Delete(id, opts)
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

// beginTaskDelete serializes the delete barrier with pause, resume, admission,
// and FIFO reconciliation. Every lifecycle path rechecks deleting after taking
// concMu, so none can commit a contradictory state once this returns.
func (s *Server) beginTaskDelete(taskID string) bool {
	s.concMu.Lock()
	defer s.concMu.Unlock()
	if s.engine.IsDeleting(taskID) {
		return false
	}
	return s.engine.BeginDelete(taskID)
}

// abortTaskDelete restores the execution barrier from the committed task row,
// not from the in-memory state observed before deletion began. Keeping the task
// paused on an unreadable row is conservative: a later explicit resume can
// safely recover it without allowing work to escape an uncertain delete.
func (s *Server) abortTaskDelete(taskID string) {
	s.concMu.Lock()
	defer s.concMu.Unlock()
	keepPaused := true
	if id, err := strconv.ParseInt(taskID, 10, 64); err == nil && s.m != nil && s.m.pg != nil {
		if persisted, getErr := s.m.taskStore.GetTask(id); getErr == nil && persisted != nil {
			keepPaused = persisted.Paused || persisted.Queued
		} else if task, ok := s.m.Task(taskID); ok {
			state := task.lifecycleSnapshot()
			keepPaused = state.Paused || state.Queued
			if getErr != nil {
				log.Printf("[task-delete] task %s 读取持久状态失败，使用内存状态恢复屏障: %v", taskID, getErr)
			}
		} else if getErr == nil {
			// The request targeted a task that does not exist. Do not retain a
			// synthetic pause entry after releasing its temporary delete barrier.
			keepPaused = false
		}
	}
	s.engine.AbortDelete(taskID, keepPaused)
}

func (s *Server) waitTaskQuiescent(ctx context.Context, taskID string) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		chatBusy := s.chatTurns.Busy(taskID)
		if s.engine.inflightCount(taskID) == 0 && !chatBusy {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
