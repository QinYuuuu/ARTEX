package trigger

import (
	"encoding/json"
	"strconv"
	"sync"
	"testing"

	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	triggerruntime "github.com/Autumn-27/artex/internal/runtime/trigger"
	"github.com/stretchr/testify/require"
)

type fakeStore struct {
	db.TriggerStore
	triggers  []*db.AgentTrigger
	findings  []db.TaskEvent
	goals     []db.TaskEvent
	timeouts  []db.TaskEvent
	toolCalls []db.TaskEvent
	tasks     []db.TaskEvent
	states    map[string]string
}

func (f *fakeStore) ListEnabledTriggers() ([]*db.AgentTrigger, error) { return f.triggers, nil }
func (f *fakeStore) TouchTriggerFire(int64) error                     { return nil }
func (f *fakeStore) GetSchedState(key string) (string, error)         { return f.states[key], nil }
func (f *fakeStore) SetSchedState(key, value string) error {
	if f.states == nil {
		f.states = map[string]string{}
	}
	f.states[key] = value
	return nil
}
func (f *fakeStore) NewFindingsSince(int64) ([]db.TaskEvent, error)   { return f.findings, nil }
func (f *fakeStore) TimedOutTasksSince(int64) ([]db.TaskEvent, error) { return f.timeouts, nil }
func (f *fakeStore) NewTasksSince(int64) ([]db.TaskEvent, error)      { return f.tasks, nil }
func (f *fakeStore) NewToolCallsSince(int64) ([]db.TaskEvent, error)  { return f.toolCalls, nil }
func (f *fakeStore) MetGoals() ([]db.TaskEvent, error)                { return f.goals, nil }

type fakeQueue struct {
	mu   sync.Mutex
	runs []triggerruntime.Run
}

func (q *fakeQueue) Submit(_ string, _ triggerruntime.Behavior, run triggerruntime.Run, _ triggerruntime.Policy) {
	q.mu.Lock()
	q.runs = append(q.runs, run)
	q.mu.Unlock()
}

func (q *fakeQueue) submitted() []triggerruntime.Run {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]triggerruntime.Run(nil), q.runs...)
}

func chatModels(t *testing.T, ready bool) *mockruntime.MockModelRuntime {
	t.Helper()
	models := mockruntime.NewMockModelRuntime(t)
	models.EXPECT().ChatReady().Return(ready).Maybe()
	return models
}

func TestTickSkipsFailedFindingReportButAdvancesWatermark(t *testing.T) {
	store := &fakeStore{
		triggers: []*db.AgentTrigger{{AgentKey: "reporter", OnToolCall: true, ToolNames: []string{"report_finding"}}},
		states:   map[string]string{schedKeyLastToolCall: "10"},
		toolCalls: []db.TaskEvent{
			{NodeID: 42, TaskID: 1, Tool: "report_finding", ToolIsErr: true, ToolOutput: "body missing"},
		},
	}
	runtime := &fakeQueue{}
	s := &service{store: store, runtime: runtime, models: chatModels(t, true)}
	s.Tick()
	require.Equal(t, "42", store.states[schedKeyLastToolCall], "failed finding must still advance the watermark")
	require.Empty(t, runtime.submitted(), "a failed finding report must not fire")
}

func TestTickFiresSelectedToolCall(t *testing.T) {
	store := &fakeStore{
		triggers: []*db.AgentTrigger{{AgentKey: "custom", OnToolCall: true, ToolNames: []string{"curl"}}},
		states:   map[string]string{schedKeyLastToolCall: "10"},
		toolCalls: []db.TaskEvent{
			{NodeID: 43, TaskID: 7, TaskDesc: "d", TaskGoal: "g", Tool: "curl", ToolInput: "in", ToolOutput: "out"},
		},
	}
	runtime := &fakeQueue{}
	s := &service{store: store, runtime: runtime, models: chatModels(t, true)}
	s.Tick()
	require.Equal(t, "43", store.states[schedKeyLastToolCall])
	runs := runtime.submitted()
	require.Len(t, runs, 1)
	require.Equal(t, "custom", runs[0].AgentKey)
	require.Equal(t, int64(7), runs[0].TaskID)
	require.True(t, runs[0].Mergeable)
	require.Contains(t, runs[0].Message, "工具: curl")
}

func TestTickSkipsWhenChatUnavailableButAdvancesWatermark(t *testing.T) {
	store := &fakeStore{
		triggers:  []*db.AgentTrigger{{AgentKey: "custom", OnToolCall: true, ToolNames: []string{"curl"}}},
		states:    map[string]string{schedKeyLastToolCall: "10"},
		toolCalls: []db.TaskEvent{{NodeID: 43, TaskID: 7, Tool: "curl"}},
	}
	runtime := &fakeQueue{}
	s := &service{store: store, runtime: runtime, models: chatModels(t, false)}
	s.Tick()
	require.Equal(t, "43", store.states[schedKeyLastToolCall])
	require.Empty(t, runtime.submitted())
}

func TestInitSeedsWatermarks(t *testing.T) {
	store := &fakeStore{
		findings:  []db.TaskEvent{{NodeID: 11}, {NodeID: 12}},
		goals:     []db.TaskEvent{{NodeID: 21}, {NodeID: 22}},
		timeouts:  []db.TaskEvent{{NodeID: 31}},
		toolCalls: []db.TaskEvent{{NodeID: 41}, {NodeID: 43}},
		tasks:     []db.TaskEvent{{NodeID: 51}},
	}
	s := &service{store: store}
	s.Init()
	require.Equal(t, "12", store.states[schedKeyLastFinding])
	var goals []int64
	require.NoError(t, json.Unmarshal([]byte(store.states[schedKeyFiredGoals]), &goals))
	require.ElementsMatch(t, []int64{21, 22}, goals)
	require.Equal(t, "31", store.states[schedKeyLastTimeout])
	require.Equal(t, "43", store.states[schedKeyLastToolCall])
	require.Equal(t, "51", store.states[schedKeyLastTaskCreate])
}

type fakeAgents struct{ agents map[string]*db.Agent }

func (f fakeAgents) GetAgentByKey(key string) (*db.Agent, error) { return f.agents[key], nil }

func TestBehaviorDefaultsAndValidation(t *testing.T) {
	agents := fakeAgents{agents: map[string]*db.Agent{
		"default":  {Key: "default", TriggerRunMode: "unknown", TriggerMergeMode: "bogus", TriggerMaxParallel: 3},
		"parallel": {Key: "parallel", TriggerRunMode: "parallel", TriggerMergeMode: "by_task", TriggerMaxParallel: 0},
	}}
	s := &service{agents: agents}
	require.Equal(t, triggerruntime.Behavior{RunMode: "serial", MergeMode: "all", MaxParallel: 3}, s.behavior("default"))
	require.Equal(t, triggerruntime.Behavior{RunMode: "parallel", MergeMode: "by_task", MaxParallel: 0}, s.behavior("parallel"))
	require.Equal(t, triggerruntime.Behavior{RunMode: "serial", MergeMode: "all", MaxParallel: 5}, s.behavior("missing"))
	require.Equal(t, triggerruntime.Behavior{RunMode: "serial", MergeMode: "all", MaxParallel: 5}, (&service{}).behavior("any"))
}

func TestFireMapsEventToQueueRun(t *testing.T) {
	runtime := &fakeQueue{}
	s := &service{store: &fakeStore{states: map[string]string{}}, runtime: runtime, models: chatModels(t, true),
		agents: fakeAgents{agents: map[string]*db.Agent{"custom": {Key: "custom", TriggerRunMode: "serial", TriggerMergeMode: "none"}}}}
	s.Fire(dtoTrigger("custom", 7, true))
	runs := runtime.submitted()
	require.Len(t, runs, 1)
	require.Equal(t, int64(7), runs[0].TaskID)
	require.True(t, runs[0].Mergeable)
	require.Equal(t, "body", runs[0].Message)
}

func dtoTrigger(agentKey string, taskID int64, mergeable bool) (out dto.TriggerFire) {
	out.AgentKey = agentKey
	out.Title = "title " + strconv.FormatInt(taskID, 10)
	out.Message = "body"
	out.TaskID = taskID
	out.TaskDesc = "d"
	out.TaskGoal = "g"
	out.Mergeable = mergeable
	return out
}

func TestFireWithoutStoreOrAvailabilityDoesNothing(t *testing.T) {
	runtime := &fakeQueue{}
	for _, s := range []*service{
		{store: nil, runtime: runtime, models: chatModels(t, true)},
		{store: &fakeStore{}, runtime: runtime, models: chatModels(t, false)},
	} {
		s.Fire(dtoTrigger("custom", 1, false))
	}
	require.Empty(t, runtime.submitted())
}
