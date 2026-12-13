package llm

import (
	"log"
	"strconv"

	"github.com/Autumn-27/artex/db"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

type profileTasks struct {
	registry interface {
		OrderedIDs() []string
		LLMRecoveryTarget(string) (int64, taskruntime.LLMState, bool)
		Notify(string)
		CommitTaskLLMState(string, taskruntime.LLMState) bool
	}
	store        db.TaskStore
	explorations func(int64) db.ExplorationStore
}

// Deleting a profile may advance or clear a chain. Re-read committed rows
// before reloading the global model. Only quota-blocked work can be reopened,
// and a paused task stays paused.
func (t profileTasks) restoreAfterDelete(models modelState) {
	for _, id := range t.registry.OrderedIDs() {
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			continue
		}
		row, err := t.store.GetTask(n)
		if err != nil || row == nil {
			continue
		}
		if !t.registry.CommitTaskLLMState(id, llmruntime.TaskState(row)) {
			continue
		}
		if expID, state, ok := t.registry.LLMRecoveryTarget(id); ok && models.TaskAvailable(state, "planner", "worker") {
			if _, err := t.explorations(expID).ReopenIntentsByBlockedReason(db.IntentBlockedLLMQuota); err != nil {
				log.Printf("[llm-profile] task %s reopen quota-blocked intents after profile delete: %v", id, err)
			}
		}
		t.registry.Notify(id)
	}
}
