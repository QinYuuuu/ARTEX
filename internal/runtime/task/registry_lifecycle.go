package task

import (
	"log"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/runtime/guard"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
)

type createdTask struct {
	scheduler *scheduler
	task      taskstate.Handle
}

func (c createdTask) Info() dto.TaskInfo { return c.task.Info() }

func (c createdTask) BeginOperation() (func(), bool) {
	id := c.task.TaskID()
	release, ok := c.scheduler.engine.BeginOperation(id)
	if !ok {
		return nil, false
	}
	if c.scheduler.Runs.Index.Exact(id) != c.task {
		release()
		return nil, false
	}
	return release, true
}

func (c createdTask) Admit(mode string) (bool, error) {
	return c.scheduler.admit(c.task, mode, false)
}

func (c createdTask) Snapshot() TaskSnapshot {
	return snapshot(c.task, c.scheduler.engine)
}

// CommitCreation publishes the committed handle and active selection together.
func (r *taskRegistry) CommitCreation(in dto.TaskCreation) (CreatedTask, error) {
	if r.execution == nil {
		return nil, errExecutionUnavailable
	}
	if len(in.Options.CompanyIDs) > 0 {
		defer r.state().LockCompanyChange()()
	}
	row, err := r.execution.Scheduler.Store.CreateTaskWithOptions(in.Description, in.Goal, in.Options)
	if err != nil {
		return nil, err
	}
	initial := initialState(row)
	if in.ParentRef != "" {
		initial.Info.ParentRef = in.ParentRef
	}
	task := r.newHandle(initial)
	r.state().Write(func(w taskstate.Writer) {
		w.Put(task)
		w.SetActive(task.TaskID())
	})
	return createdTask{scheduler: r.execution.Scheduler, task: task}, nil
}

// Each incarnation has its own guard, including tasks restored under an old ID.
func (r *taskRegistry) newHandle(initial dto.TaskInitialState) taskstate.Handle {
	return taskstate.NewHandle(initial.Info, initial.Lifecycle, initial.LLM, guard.NewWithInterceptor(r.execution.Interceptor))
}

// Read outside the membership lock. Publish only missing tasks so archive
// restoration never replaces a live handle or its pending work.
func (r *taskRegistry) loadExisting() []taskstate.Handle {
	rows, err := r.execution.Scheduler.Store.ListTasks()
	if err != nil {
		log.Printf("[task] reload: %v", err)
		return nil
	}
	states := make([]dto.TaskInitialState, len(rows))
	for i, row := range rows {
		states[i] = initialState(row)
	}
	var loaded []taskstate.Handle
	r.state().Write(func(tasks taskstate.Writer) {
		for _, initial := range states {
			if tasks.Get(initial.Info.ID) != nil {
				continue
			}
			t := r.newHandle(initial)
			tasks.Put(t)
			loaded = append(loaded, t)
		}
		if tasks.ActiveID() == "" {
			var newest taskstate.Handle
			for _, t := range tasks.List() {
				if newest == nil || t.Info().CreatedAt > newest.Info().CreatedAt {
					newest = t
				}
			}
			if newest != nil {
				tasks.SetActive(newest.TaskID())
			}
		}
	})
	if len(loaded) > 0 {
		log.Printf("[task] reloaded %d task(s) from PG", len(loaded))
	}
	return loaded
}

// Notify looks up the handle after a successful write and releases the
// registry lock before waking it. A task removed during the write is skipped.
func (r *taskRegistry) Notify(id string) {
	if task := r.state().Exact(id); task != nil {
		task.Notify()
	}
}

// CommitTaskLLMState publishes a committed chain to the current task instance.
func (r *taskRegistry) CommitTaskLLMState(id string, state LLMState) bool {
	return r.state().CommitTaskLLMState(id, state)
}

// RestoreAfterLLMProfileDelete refreshes committed chains before the global
// model is reapplied. Database reads and provider checks run outside registry locks.
func (r *taskRegistry) RestoreAfterLLMProfileDelete() {
	if r.execution == nil {
		return
	}
	s := r.execution.Scheduler
	for _, task := range r.state().Ordered() {
		id := task.TaskID()
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			continue
		}
		row, err := s.Store.GetTask(n)
		if err != nil || row == nil || !r.CommitTaskLLMState(id, ModelState(row)) {
			continue
		}
		// A manual switch may have published a newer revision during the read.
		live := r.state().Exact(id)
		if live != nil && !live.LifecycleState().Terminal && s.engine.agents.modelsAvailable(live.TaskLLMState(), "planner", "worker") {
			if _, err := s.Nodes.ReopenIntentsByBlockedReason(live.Info().ExplorationID, db.IntentBlockedLLMQuota); err != nil {
				log.Printf("[llm-profile] task %s reopen quota-blocked intents after profile delete: %v", id, err)
			}
		}
		r.Notify(id)
	}
}

// CommitMetadata orders name and pin changes with other task state writes.
// A missing row or a task removed during the commit leaves nothing to publish.
func (r *taskRegistry) CommitMetadata(id string, commit func() (*dto.TaskMetadata, error)) (bool, error) {
	defer r.state().LockStateChange()()
	metadata, err := commit()
	if err != nil || metadata == nil {
		return false, err
	}
	task := r.state().Exact(id)
	if task == nil {
		return false, nil
	}
	task.SetMetadata(*metadata)
	return true, nil
}

// CommitCategoryChange orders persistence and publication with task metadata
// writes and reassignment. A nil category means deletion. A failed commit
// leaves live state unchanged; the component owns the Store operation.
func (r *taskRegistry) CommitCategoryChange(id int64, commit func() (*dto.TaskCategory, error)) error {
	defer r.state().LockStateChange()()
	category, err := commit()
	if err != nil {
		return err
	}
	r.state().Read(func(tasks taskstate.View) {
		for _, task := range tasks.List() {
			task.UpdateCategory(func(currentID *int64, name string) (*int64, string) {
				if currentID == nil || *currentID != id {
					return currentID, name
				}
				if category == nil {
					return nil, ""
				}
				return currentID, category.Name
			})
		}
	})
	return nil
}

// CommitCategoryAssignment serializes a single or batch assignment with category
// changes and task metadata writes. The commit returns only persisted task IDs
// and the category name. Resolve handles after commit, then release the registry
// read lock before updating them, preserving the assignment lock order.
func (r *taskRegistry) CommitCategoryAssignment(categoryID *int64, commit func() ([]string, string, error)) error {
	defer r.state().LockStateChange()()
	ids, name, err := commit()
	if err != nil {
		return err
	}
	var handles []taskstate.Handle
	r.state().Read(func(tasks taskstate.View) {
		for _, id := range ids {
			if task := tasks.Get(id); task != nil {
				handles = append(handles, task)
			}
		}
	})
	for _, task := range handles {
		task.UpdateCategory(func(*int64, string) (*int64, string) {
			if categoryID == nil {
				return nil, name
			}
			id := *categoryID
			return &id, name
		})
	}
	return nil
}

// CommitCompanyDeletion orders persistence and live association publication with
// task creation. The component supplies the Store operation; this runtime owns
// the shared lock and publishes only after that operation succeeds.
func (r *taskRegistry) CommitCompanyDeletion(id int64, commit func() (int64, error)) (int64, error) {
	defer r.state().LockCompanyChange()()
	assetsDeleted, err := commit()
	if err != nil {
		return 0, err
	}
	r.state().Write(func(tasks taskstate.Writer) {
		for _, task := range tasks.List() {
			task.UpdateCompanyIDs(func(ids []int64) []int64 {
				remaining := make([]int64, 0, len(ids))
				for _, companyID := range ids {
					if companyID != id {
						remaining = append(remaining, companyID)
					}
				}
				return remaining
			})
		}
	})
	return assetsDeleted, nil
}

func (r *taskRegistry) Forget(id string, numericID int64) {
	r.state().Forget(id, numericID)
}
