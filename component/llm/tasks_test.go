package llm

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

type recoveryRegistry struct {
	ids       []string
	published map[string]taskruntime.LLMState
	notified  []string
}

func (r *recoveryRegistry) OrderedIDs() []string { return r.ids }
func (r *recoveryRegistry) CommitTaskLLMState(id string, state taskruntime.LLMState) bool {
	if id == "2" {
		return false
	} // removed during the store read
	r.published[id] = state
	return true
}

func (r *recoveryRegistry) LLMRecoveryTarget(id string) (int64, taskruntime.LLMState, bool) {
	if id == "4" { // A manual switch has exhausted a newer chain.
		return 40, taskruntime.LLMState{ProfileIDs: []int64{4}}, true
	}
	return 50, r.published[id], id != "3"
}
func (r *recoveryRegistry) Notify(id string) { r.notified = append(r.notified, id) }

func TestProfileRecoverySkipsMissingTerminalAndUnavailableTasks(t *testing.T) {
	registry := &recoveryRegistry{ids: []string{"1", "2", "3", "4", "5"}, published: make(map[string]taskruntime.LLMState)}
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().GetTask(int64(1)).Return(nil, errors.New("missing")).Once()
	for _, id := range []int64{2, 3, 4, 5} {
		store.EXPECT().GetTask(id).Return(&db.Task{ID: id, LLMChainRevision: id, LLMFailoverState: "default"}, nil).Once()
	}
	exploration := mockdb.NewMockExplorationNodeStore(t)
	exploration.EXPECT().ReopenIntentsByBlockedReason(int64(50), db.IntentBlockedLLMQuota).Return(int64(0), errors.New("best effort")).Once()
	tasks := profileTasks{registry: registry, store: store, nodes: exploration}
	models := mockruntime.NewMockModelRuntime(t)
	models.EXPECT().TaskAvailable(taskruntime.LLMState{ProfileIDs: []int64{4}}, []string{"planner", "worker"}).Return(false).Once()
	models.EXPECT().TaskAvailable(taskruntime.LLMState{ChainRevision: 5, FailoverState: "default"}, []string{"planner", "worker"}).Return(true).Once()
	tasks.restoreAfterDelete(models)
	require.Equal(t, []string{"3", "4", "5"}, registry.notified)
	require.Len(t, registry.published, 3)
	require.Equal(t, taskruntime.LLMState{ChainRevision: 5, FailoverState: "default"}, registry.published["5"])
}
