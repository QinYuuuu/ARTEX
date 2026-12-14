package server

import (
	"database/sql"
	"errors"
	"log"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	taskscomponent "github.com/Autumn-27/artex/component/tasks"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/guard"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// taskStorage adapts committed rows to the current live task implementation.
// Only the registry publishes or removes handles.
type taskStorage struct {
	tasks       db.TaskStore
	pg          *db.DB
	interceptor component.InterceptPolicy
	cfg         *config.Config
	dir         string
}

func (s *Runtime) taskStorage() taskStorage {
	return taskStorage{tasks: s.taskStore, pg: s.pg, interceptor: s.interceptor, cfg: s.resourceConfig, dir: s.dir}
}

// loadExisting rebuilds in-memory task handles from the PG task registry. It is
// used on startup and by archive restoration.
func (store taskStorage) loadExisting(registry *taskruntime.Registry) []*Task {
	if store.tasks == nil {
		return nil
	}
	pts, err := store.tasks.ListTasks()
	if err != nil {
		log.Printf("[task] reload: %v", err)
		return nil
	}
	var loaded []*Task
	registry.Write(func(tasks taskruntime.Writer) {
		for _, pt := range pts {
			id := strconv.FormatInt(pt.ID, 10)
			if tasks.Get(id) != nil {
				continue
			}
			var exploration db.ExplorationStore
			if store.pg != nil {
				exploration = store.pg.Exploration(pt.ExplorationID)
			}
			t := taskFromPG(pt, exploration, store.interceptor)
			tasks.Put(t)
			loaded = append(loaded, t)
		}
		if tasks.ActiveID() == "" {
			var newest *Task
			for _, t := range taskHandles(tasks.List()) {
				if newest == nil || t.CreatedAt > newest.CreatedAt {
					newest = t
				}
			}
			if newest != nil {
				tasks.SetActive(newest.ID)
			}
		}
	})
	if len(loaded) > 0 {
		log.Printf("[task] reloaded %d task(s) from PG", len(loaded))
	}
	return loaded
}

// ApplyPause persists only. The task runtime owns publishing the committed
// pause to the live handle under the shared state-change lock.
func (store taskStorage) ApplyPause(id string) (string, error) {
	n, err := parseTaskID(id)
	if err != nil {
		return "", err
	}
	mode, err := store.tasks.ApplyTaskPause(n)
	if errors.Is(err, sql.ErrNoRows) {
		return "", taskruntime.ErrLifecycleConflict
	}
	return mode, err
}

// ApplyAdmission persists the scheduler-controlled lifecycle fields. The task
// runtime publishes the returned commit after this succeeds.
func (store taskStorage) ApplyAdmission(id, expectedStatus, status string, queued bool, mode string, preservePosition bool) (taskruntime.AdmissionCommit, error) {
	n, err := parseTaskID(id)
	if err != nil {
		return taskruntime.AdmissionCommit{}, err
	}
	committed, err := store.tasks.ApplyTaskAdmission(n, status, queued, mode, preservePosition, expectedStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return taskruntime.AdmissionCommit{}, taskruntime.ErrLifecycleConflict
	}
	if err != nil {
		return taskruntime.AdmissionCommit{}, err
	}
	return taskruntime.AdmissionCommit{
		QueueMode:   committed.QueueMode,
		QueuedAt:    committed.QueuedAt,
		CompletedAt: committed.CompletedAt,
		FirstRunAt:  committed.FirstRunAt,
		DeadlineAt:  committed.DeadlineAt,
	}, nil
}

// Enqueue persists the concurrency hold and returns the committed position.
func (store taskStorage) Enqueue(id, mode string) (time.Time, string, error) {
	n, err := parseTaskID(id)
	if err != nil {
		return time.Time{}, "", err
	}
	queuedAt, committedMode, err := store.tasks.EnqueueTask(n, mode)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, "", taskruntime.ErrLifecycleConflict
	}
	return queuedAt, committedMode, err
}

// StampFirstRun persists first_run_at and the absolute deadline.
func (store taskStorage) StampFirstRun(id string, timeoutSeconds int) (*time.Time, error) {
	n, err := parseTaskID(id)
	if err != nil {
		return nil, err
	}
	return store.tasks.StampFirstRun(n, timeoutSeconds)
}

// SetTerminalStatusGuarded commits a terminal status only for the first writer.
func (store taskStorage) SetTerminalStatusGuarded(id, status string) (bool, error) {
	n, err := parseTaskID(id)
	if err != nil {
		return false, err
	}
	return store.tasks.SetTerminalStatusGuarded(n, status)
}

// SetStatus persists a lifecycle status and reports whether it is terminal.
func (store taskStorage) SetStatus(id, status string) (bool, error) {
	n, err := parseTaskID(id)
	if err != nil {
		return false, err
	}
	if err := store.tasks.SetStatus(n, status); err != nil {
		return false, err
	}
	return db.IsTerminal(status), nil
}

func parseTaskID(id string) (int64, error) {
	return strconv.ParseInt(id, 10, 64)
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
		if id, err := parseTaskID(raw); err == nil {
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

// unixOrZero returns t's unix seconds, or 0 when the time is nil.
func unixOrZero(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.Unix()
}

func unixNanoOrZero(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.UnixNano()
}

func taskFromPG(pt *db.Task, store db.ExplorationStore, ic component.InterceptPolicy) *Task {
	t := &Task{
		TaskInfo: dto.TaskInfo{
			ID: strconv.FormatInt(pt.ID, 10), ExplorationID: pt.ExplorationID,
			Description: pt.Description, Goal: pt.Goal, CreatedAt: pt.CreatedAt.Unix(), ParentRef: pt.ParentRef,
			TimeoutSeconds: pt.TimeoutSeconds, PlanHeartbeatSeconds: pt.PlanHeartbeatSeconds,
			CoverageEnabled: pt.CoverageEnabled,
		},
		Store: store, Guard: guard.NewWithInterceptor(ic),
	}
	t.state.UpdateLifecycle(func(state *taskruntime.LifecycleSnapshot) {
		*state = taskruntime.LifecycleSnapshot{
			Name: pt.Name, CategoryID: pt.CategoryID, CategoryName: pt.CategoryName,
			PinnedAt: unixOrZero(pt.PinnedAt),
			Paused:   pt.Paused, Queued: pt.Queued,
			QueuedAt: unixNanoOrZero(pt.QueuedAt), QueueMode: pt.QueueMode,
			CompletedAt: unixOrZero(pt.CompletedAt), Status: pt.Status,
			SourceTaskIDs: pt.SourceTaskIDs, CompanyIDs: pt.CompanyIDs,
			FirstRunAt: unixOrZero(pt.FirstRunAt), DeadlineAt: unixOrZero(pt.DeadlineAt),
		}
	})
	t.SetTaskLLMState(taskruntime.LLMState{
		ProfileID: pt.LLMProfileID, ActiveID: pt.ActiveLLMProfileID, ProfileIDs: pt.LLMProfileIDs,
		ChainRevision: pt.LLMChainRevision, FailoverState: pt.LLMFailoverState, FailoverReason: pt.LLMFailoverReason,
	})
	return t
}
