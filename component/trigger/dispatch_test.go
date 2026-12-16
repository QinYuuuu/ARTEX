package trigger

import (
	"encoding/json"
	"strconv"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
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
	queue := mockruntime.NewMockTriggerQueue(t)
	s := &service{store: store, runtime: queue, models: chatModels(t, true)}
	s.Tick()
	require.Equal(t, "42", store.states[schedKeyLastToolCall], "failed finding must still advance the watermark")
	queue.AssertNumberOfCalls(t, "Submit", 0)
}

func TestTickFiresSelectedToolCall(t *testing.T) {
	store := &fakeStore{
		triggers: []*db.AgentTrigger{{AgentKey: "custom", OnToolCall: true, ToolNames: []string{"curl"}}},
		states:   map[string]string{schedKeyLastToolCall: "10"},
		toolCalls: []db.TaskEvent{
			{NodeID: 43, TaskID: 7, TaskDesc: "d", TaskGoal: "g", Tool: "curl", ToolInput: "in", ToolOutput: "out"},
		},
	}
	queue := mockruntime.NewMockTriggerQueue(t)
	s := &service{store: store, runtime: queue, models: chatModels(t, true)}
	queue.EXPECT().Submit(dto.TriggerFire{
		AgentKey: "custom", Title: "工具触发 · curl · task#7",
		Message: "\n\n【本次由工具调用触发】\n工具: curl\n入参: in\n返回: out",
		TaskID:  7, TaskDesc: "d", TaskGoal: "g", Mergeable: true,
	}, dto.TriggerBehavior{RunMode: "serial", MergeMode: "all", MaxParallel: 5}).Return(dto.TriggerBatch{}, nil).Once()
	s.Tick()
	require.Equal(t, "43", store.states[schedKeyLastToolCall])
}

func TestTickSkipsWhenChatUnavailableButAdvancesWatermark(t *testing.T) {
	store := &fakeStore{
		triggers:  []*db.AgentTrigger{{AgentKey: "custom", OnToolCall: true, ToolNames: []string{"curl"}}},
		states:    map[string]string{schedKeyLastToolCall: "10"},
		toolCalls: []db.TaskEvent{{NodeID: 43, TaskID: 7, Tool: "curl"}},
	}
	queue := mockruntime.NewMockTriggerQueue(t)
	s := &service{store: store, runtime: queue, models: chatModels(t, false)}
	s.Tick()
	require.Equal(t, "43", store.states[schedKeyLastToolCall])
	queue.AssertNumberOfCalls(t, "Submit", 0)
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

func TestBehaviorDefaultsAndValidation(t *testing.T) {
	agents := mockdb.NewMockAgentStore(t)
	agents.EXPECT().GetAgentByKey("default").Return(&db.Agent{
		Key: "default", TriggerRunMode: "unknown", TriggerMergeMode: "bogus", TriggerMaxParallel: 3,
	}, nil).Once()
	agents.EXPECT().GetAgentByKey("parallel").Return(&db.Agent{
		Key: "parallel", TriggerRunMode: "parallel", TriggerMergeMode: "by_task", TriggerMaxParallel: 0,
	}, nil).Once()
	agents.EXPECT().GetAgentByKey("missing").Return(nil, nil).Once()
	s := &service{agents: agents}
	require.Equal(t, dto.TriggerBehavior{RunMode: "serial", MergeMode: "all", MaxParallel: 3}, s.behavior("default"))
	require.Equal(t, dto.TriggerBehavior{RunMode: "parallel", MergeMode: "by_task", MaxParallel: 0}, s.behavior("parallel"))
	require.Equal(t, dto.TriggerBehavior{RunMode: "serial", MergeMode: "all", MaxParallel: 5}, s.behavior("missing"))
	require.Equal(t, dto.TriggerBehavior{RunMode: "serial", MergeMode: "all", MaxParallel: 5}, (&service{}).behavior("any"))
}

func TestFireMapsEventToQueueRun(t *testing.T) {
	agents := mockdb.NewMockAgentStore(t)
	agents.EXPECT().GetAgentByKey("custom").Return(&db.Agent{
		Key: "custom", TriggerRunMode: "serial", TriggerMergeMode: "none",
	}, nil).Once()
	queue := mockruntime.NewMockTriggerQueue(t)
	s := &service{store: &fakeStore{}, agents: agents, runtime: queue, models: chatModels(t, true)}
	queue.EXPECT().Submit(dto.TriggerFire{
		AgentKey: "custom", Title: "title 7", Message: "body",
		TaskID: 7, TaskDesc: "d", TaskGoal: "g", Mergeable: true,
	}, dto.TriggerBehavior{RunMode: "serial", MergeMode: "none"}).Return(dto.TriggerBatch{}, nil).Once()
	s.Fire(dtoTrigger("custom", 7, true))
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
	queue := mockruntime.NewMockTriggerQueue(t)
	for _, s := range []*service{
		{store: nil, runtime: queue, models: chatModels(t, true)},
		{store: &fakeStore{}, runtime: queue, models: chatModels(t, false)},
	} {
		s.Fire(dtoTrigger("custom", 1, false))
	}
	queue.AssertNumberOfCalls(t, "Submit", 0)
}
