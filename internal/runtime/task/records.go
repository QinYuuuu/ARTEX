package task

import (
	"log"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/runtime/guard"
)

// LoadExisting reads outside the membership lock. Publish only missing tasks
// so archive restoration never replaces a live handle or its pending work.
func (r *Registry) LoadExisting(store db.TaskStore, interceptor component.InterceptPolicy) []Handle {
	if store == nil {
		return nil
	}
	pts, err := store.ListTasks()
	if err != nil {
		log.Printf("[task] reload: %v", err)
		return nil
	}
	var loaded []Handle
	r.Write(func(tasks Writer) {
		for _, pt := range pts {
			id := strconv.FormatInt(pt.ID, 10)
			if tasks.Get(id) != nil {
				continue
			}
			t := handleFromRecord(pt, "", interceptor)
			tasks.Put(t)
			loaded = append(loaded, t)
		}
		if tasks.ActiveID() == "" {
			var newest Handle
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

// Only validated task creation values reach the runtime. Preserve the legacy
// handling of non-numeric source IDs and empty lists.
func createOptions(in dto.TaskCreate) db.TaskCreateOptions {
	var sources []int64
	if len(in.SourceTaskIDs) > 0 {
		sources = make([]int64, 0, len(in.SourceTaskIDs))
		for _, raw := range in.SourceTaskIDs {
			if id, err := strconv.ParseInt(raw, 10, 64); err == nil {
				sources = append(sources, id)
			}
		}
	}
	var rules []db.TaskInterceptRuleInput
	for _, rule := range in.InterceptRules {
		rules = append(rules, db.TaskInterceptRuleInput(rule))
	}
	return db.TaskCreateOptions{
		Name:                 in.Name,
		CategoryID:           in.CategoryID,
		SourceTaskIDs:        sources,
		CompanyIDs:           in.CompanyIDs,
		LLMProfileIDs:        in.LLMProfileIDs,
		TimeoutSeconds:       in.TimeoutSeconds,
		PlanHeartbeatSeconds: in.PlanHeartbeatSeconds,
		CoverageEnabled:      in.CoverageEnabled,
		InterceptRules:       rules,
	}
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

// Creation and reload share the same copy boundary and allocate a fresh guard.
// A spawned task exposes its parent before the best-effort reference write.
func handleFromRecord(pt *db.Task, parent string, ic component.InterceptPolicy) Handle {
	info := dto.TaskInfo{
		ID: strconv.FormatInt(pt.ID, 10), ExplorationID: pt.ExplorationID,
		Description: pt.Description, Goal: pt.Goal, CreatedAt: pt.CreatedAt.Unix(), ParentRef: pt.ParentRef,
		TimeoutSeconds: pt.TimeoutSeconds, PlanHeartbeatSeconds: pt.PlanHeartbeatSeconds,
		CoverageEnabled: pt.CoverageEnabled,
	}
	if parent != "" {
		info.ParentRef = parent
	}
	lifecycle := LifecycleSnapshot{
		Name: pt.Name, CategoryID: pt.CategoryID, CategoryName: pt.CategoryName,
		PinnedAt: unixOrZero(pt.PinnedAt),
		Paused:   pt.Paused, Queued: pt.Queued,
		QueuedAt: unixNanoOrZero(pt.QueuedAt), QueueMode: pt.QueueMode,
		CompletedAt: unixOrZero(pt.CompletedAt), Status: pt.Status,
		SourceTaskIDs: pt.SourceTaskIDs, CompanyIDs: pt.CompanyIDs,
		FirstRunAt: unixOrZero(pt.FirstRunAt), DeadlineAt: unixOrZero(pt.DeadlineAt),
	}
	llm := LLMState{
		ProfileID: pt.LLMProfileID, ActiveID: pt.ActiveLLMProfileID, ProfileIDs: pt.LLMProfileIDs,
		ChainRevision: pt.LLMChainRevision, FailoverState: pt.LLMFailoverState, FailoverReason: pt.LLMFailoverReason,
	}
	return NewHandle(info, lifecycle, llm, guard.NewWithInterceptor(ic))
}
