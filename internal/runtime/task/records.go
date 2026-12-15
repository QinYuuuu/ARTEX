package task

import (
	"log"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/internal/runtime/guard"
)

// Each incarnation has its own guard, including tasks restored under an old ID.
func (r *taskRegistry) newHandle(initial dto.TaskInitialState) Handle {
	return NewHandle(initial.Info, LifecycleSnapshot(initial.Lifecycle), initial.LLM, guard.NewWithInterceptor(r.execution.Interceptor))
}

// Read outside the membership lock. Publish only missing tasks so archive
// restoration never replaces a live handle or its pending work.
func (r *taskRegistry) loadExisting() []Handle {
	states, err := r.execution.Recovery.ListTasks()
	if err != nil {
		log.Printf("[task] reload: %v", err)
		return nil
	}
	var loaded []Handle
	r.Write(func(tasks Writer) {
		for _, initial := range states {
			if tasks.Get(initial.Info.ID) != nil {
				continue
			}
			t := r.newHandle(initial)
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
