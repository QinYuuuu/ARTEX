package tasks

import (
	"errors"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestUpdateLLMValidationAndMapping(t *testing.T) {
	profiles := mockdb.NewMockLLMStore(t)
	tasks := mockdb.NewMockTaskStore(t)
	nodes := mockdb.NewMockExplorationNodeStore(t)
	registry := registryWithTask(t, "7")
	scheduler := mockruntime.NewMockTaskScheduler(t)
	ids := []int64{8, 2}
	active := int64(2)
	before := taskruntime.LLMState{ActiveID: &active}
	after := taskruntime.LLMState{ProfileIDs: ids, ActiveID: &active, FailoverState: "ok"}
	s := &service{
		registry: registry, scheduler: scheduler, profiles: profiles, tasks: tasks,
		nodes: nodes,
	}

	profiles.EXPECT().ProfileByID(int64(8)).Return(&db.LLMProfile{APIKey: " key "}, nil).Once()
	profiles.EXPECT().ProfileByID(int64(2)).Return(&db.LLMProfile{APIKey: "key"}, nil).Once()
	registry.EXPECT().TaskLLMState("7").Return(before, true).Once()
	tasks.EXPECT().ReplaceTaskLLMProfiles(int64(7), ids, active).Return(nil).Once()
	tasks.EXPECT().GetTask(int64(7)).Return(&db.Task{
		ID: 7, Status: "running", LLMProfileIDs: ids, ActiveLLMProfileID: &active,
		LLMChainRevision: 3, LLMFailoverState: "ok",
	}, nil).Once()
	registry.EXPECT().CommitTaskLLMState("7", taskruntime.LLMState{
		ProfileIDs: ids, ActiveID: &active, ChainRevision: 3, FailoverState: "ok",
	}).Return(true).Once()
	registry.EXPECT().ExplorationID("7").Return(70, true).Once()
	nodes.EXPECT().ReopenIntentsByBlockedReason(int64(70), db.IntentBlockedLLMQuota).Return(int64(2), nil).Once()
	registry.EXPECT().Notify("7").Once()
	scheduler.EXPECT().Reconcile().Once()
	registry.EXPECT().TaskLLMState("7").Return(after, true).Once()

	out, err := s.UpdateLLM(t.Context(), "7", dto.TaskLLMPatch{LLMProfileIDs: ids, ActiveLLMProfileID: &active})
	require.NoError(t, err)
	require.Equal(t, []int64{8, 2}, out.LLMProfileIDs)
	require.EqualValues(t, 2, out.ReopenedIntents)
	require.Equal(t, "ok", out.LLMFailoverState)
	require.Nil(t, out.SwitchEvent)
}

func TestUpdateLLMTerminalTaskDoesNotReopenIntents(t *testing.T) {
	profiles := mockdb.NewMockLLMStore(t)
	tasks := mockdb.NewMockTaskStore(t)
	registry := registryWithTask(t, "7")
	scheduler := mockruntime.NewMockTaskScheduler(t)
	active := int64(2)
	before := taskruntime.LLMState{ActiveID: &active}
	after := taskruntime.LLMState{ActiveID: &active}
	s := &service{registry: registry, scheduler: scheduler, profiles: profiles, tasks: tasks}

	profiles.EXPECT().ProfileByID(int64(2)).Return(&db.LLMProfile{APIKey: "key"}, nil).Once()
	registry.EXPECT().TaskLLMState("7").Return(before, true).Once()
	tasks.EXPECT().ReplaceTaskLLMProfiles(int64(7), []int64{2}, active).Return(nil).Once()
	tasks.EXPECT().GetTask(int64(7)).Return(&db.Task{ID: 7, Status: "done", LLMProfileIDs: []int64{2}, ActiveLLMProfileID: &active}, nil).Once()
	registry.EXPECT().CommitTaskLLMState("7", mock.Anything).Return(true).Once()
	registry.EXPECT().Notify("7").Once()
	scheduler.EXPECT().Reconcile().Once()
	registry.EXPECT().TaskLLMState("7").Return(after, true).Once()

	out, err := s.UpdateLLM(t.Context(), "7", dto.TaskLLMPatch{LLMProfileIDs: []int64{2}, ActiveLLMProfileID: &active})
	require.NoError(t, err)
	require.Zero(t, out.ReopenedIntents)
}

func TestUpdateLLMEmitsSwitchActivity(t *testing.T) {
	profiles := mockdb.NewMockLLMStore(t)
	tasks := mockdb.NewMockTaskStore(t)
	nodes := mockdb.NewMockExplorationNodeStore(t)
	registry := registryWithTask(t, "7")
	engine := mockruntime.NewMockEngine(t)
	scheduler := mockruntime.NewMockTaskScheduler(t)
	previous, next := int64(4), int64(2)
	before := taskruntime.LLMState{ActiveID: &previous}
	after := taskruntime.LLMState{ActiveID: &next}
	s := &service{registry: registry, engine: engine, scheduler: scheduler, profiles: profiles, tasks: tasks,
		nodes: nodes}

	profiles.EXPECT().ProfileByID(int64(2)).Return(&db.LLMProfile{ID: 2, APIKey: "key"}, nil).Once()
	registry.EXPECT().TaskLLMState("7").Return(before, true).Once()
	tasks.EXPECT().ReplaceTaskLLMProfiles(int64(7), []int64{2}, next).Return(nil).Once()
	tasks.EXPECT().GetTask(int64(7)).Return(&db.Task{ID: 7, Status: "running", LLMProfileIDs: []int64{2}, ActiveLLMProfileID: &next}, nil).Once()
	registry.EXPECT().CommitTaskLLMState("7", mock.Anything).Return(true).Once()
	registry.EXPECT().ExplorationID("7").Return(70, true).Once()
	nodes.EXPECT().ReopenIntentsByBlockedReason(int64(70), db.IntentBlockedLLMQuota).Return(int64(0), nil).Once()
	registry.EXPECT().Notify("7").Once()
	scheduler.EXPECT().Reconcile().Once()
	registry.EXPECT().TaskLLMState("7").Return(after, true).Once()
	profiles.EXPECT().ProfileByID(int64(4)).Return(&db.LLMProfile{ID: 4, Name: "old", Format: "openai", Model: "m1"}, nil).Once()
	profiles.EXPECT().ProfileByID(int64(2)).Return(&db.LLMProfile{ID: 2, Name: "new", Format: "openai", Model: "m2"}, nil).Once()
	emitted := dto.ActivityEvent{ID: 9, Kind: "llm_switch", CreatedAt: time.Unix(100, 0).UTC()}
	engine.EXPECT().EmitTaskActivity("7", mock.Anything).Run(func(_ string, a taskruntime.Activity) {
		require.Equal(t, "llm_switch", a.Kind)
		require.Equal(t, "system", a.Worker)
		require.False(t, a.IsError)
		require.Equal(t, "用户手动将任务 LLM 从 old（openai / m1） 切换到 new（openai / m2）", a.Summary)
		require.Equal(t, a.Summary, a.Detail)
		require.JSONEq(t, `{"llm_transition":{
			"mode":"manual","reason":"用户手动切换任务 LLM",
			"previous":{"id":4,"name":"old","format":"openai","model":"m1"},
			"next":{"id":2,"name":"new","format":"openai","model":"m2"}
		}}`, string(a.Metadata))
	}).Return(emitted, nil).Once()

	out, err := s.UpdateLLM(t.Context(), "7", dto.TaskLLMPatch{LLMProfileIDs: []int64{2}, ActiveLLMProfileID: &next})
	require.NoError(t, err)
	require.NotNil(t, out.SwitchEvent)
	require.Equal(t, &dto.Activity{Seq: 9, Kind: "llm_switch", TS: "1970-01-01T00:01:40Z"}, out.SwitchEvent)
}

func TestUpdateLLMRejectsInvalidProfilesBeforeReplacement(t *testing.T) {
	const invalid = "LLM 配置 id 无效或重复"
	const unavailable = "LLM 配置 #3 不存在或未设置 API Key"
	for _, tc := range []struct {
		name    string
		ids     []int64
		profile *db.LLMProfile
		failure error
		want    string
	}{
		{"zero", []int64{0}, nil, nil, invalid},
		{"negative", []int64{-1}, nil, nil, invalid},
		{"duplicate", []int64{3, 3}, &db.LLMProfile{APIKey: "key"}, nil, invalid},
		{"missing before invalid id", []int64{3, 0}, nil, nil, unavailable},
		{"empty key", []int64{3}, &db.LLMProfile{}, nil, unavailable},
		{"blank key", []int64{3}, &db.LLMProfile{APIKey: " \t\n "}, nil, unavailable},
		{"lookup failure", []int64{3}, &db.LLMProfile{APIKey: "key"}, errors.New("read failed"), unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profiles := mockdb.NewMockLLMStore(t)
			if tc.ids[0] > 0 {
				profiles.EXPECT().ProfileByID(tc.ids[0]).Return(tc.profile, tc.failure).Once()
			}
			s := &service{profiles: profiles, registry: registryWithTask(t, "7")}
			_, err := s.UpdateLLM(t.Context(), "7", dto.TaskLLMPatch{LLMProfileIDs: tc.ids})
			require.Equal(t, apperrors.New(apperrors.Invalid, tc.want), err)
		})
	}
}

func TestUpdateLLMRejectsInvalidReplacement(t *testing.T) {
	tasks := mockdb.NewMockTaskStore(t)
	registry := registryWithTask(t, "7")
	tasks.EXPECT().ReplaceTaskLLMProfiles(int64(7), []int64(nil), int64(0)).Return(errors.New("replace failed")).Once()
	registry.EXPECT().TaskLLMState("7").Return(taskruntime.LLMState{}, true).Once()
	s := &service{registry: registry, tasks: tasks}
	_, err := s.UpdateLLM(t.Context(), "7", dto.TaskLLMPatch{})
	require.Equal(t, apperrors.New(apperrors.Invalid, "replace failed"), err)
}

func TestUpdateLLMChecksTaskBeforeProfiles(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().Exists("missing").Return(false).Once()
	registry.EXPECT().Exists("7").Return(true).Once()
	s := &service{registry: registry}
	patch := dto.TaskLLMPatch{LLMProfileIDs: []int64{3}}
	_, err := s.UpdateLLM(t.Context(), "missing", patch)
	require.Equal(t, apperrors.New(apperrors.NotFound, "task not found"), err)
	_, err = s.UpdateLLM(t.Context(), "7", patch)
	require.Equal(t, apperrors.New(apperrors.Invalid, "LLM 配置 #3 不存在或未设置 API Key"), err)
}

func TestLLMResolutionFallsBackToGlobalEnvironment(t *testing.T) {
	agents := mockdb.NewMockAgentStore(t)
	profiles := mockdb.NewMockLLMStore(t)
	registry := registryWithTask(t, "7")
	registry.EXPECT().TaskLLMState("7").Return(taskruntime.LLMState{}, true).Once()
	for _, key := range []string{"mainagent", "planner", "worker"} {
		agents.EXPECT().GetAgentByKey(key).Return(nil, nil).Once()
	}
	profiles.EXPECT().ActiveProfile().Return(nil, nil).Times(3)
	s := &service{registry: registry, agents: agents, profiles: profiles}
	out, err := s.LLMResolution(t.Context(), "7")
	require.NoError(t, err)
	require.Equal(t, "global", out.MainAgent.Source)
	require.False(t, out.MainAgent.Available)
}

func TestLLMResolutionPrefersAgentBinding(t *testing.T) {
	agents := mockdb.NewMockAgentStore(t)
	profiles := mockdb.NewMockLLMStore(t)
	registry := registryWithTask(t, "7")
	binding := int64(4)
	registry.EXPECT().TaskLLMState("7").Return(taskruntime.LLMState{}, true).Once()
	for _, key := range []string{"mainagent", "planner", "worker"} {
		agents.EXPECT().GetAgentByKey(key).Return(&db.Agent{LLMProfileID: &binding}, nil).Once()
		profiles.EXPECT().ProfileByID(binding).Return(&db.LLMProfile{ID: binding, APIKey: "key", Name: "bound", Format: "openai", Model: "m"}, nil).Once()
	}
	models := mockruntime.NewMockModelRuntime(t)
	models.EXPECT().ProfileAvailable(binding).Return(true).Times(3)
	s := &service{registry: registry, agents: agents, profiles: profiles, providers: models}
	out, err := s.LLMResolution(t.Context(), "7")
	require.NoError(t, err)
	require.True(t, out.MainAgent.Available)
	require.Equal(t, "agent_binding", out.MainAgent.Source)
	require.Equal(t, binding, *out.MainAgent.ProfileID)
}

func TestLLMResolutionReportsExhaustedTaskChain(t *testing.T) {
	agents := mockdb.NewMockAgentStore(t)
	registry := registryWithTask(t, "7")
	registry.EXPECT().TaskLLMState("7").Return(taskruntime.LLMState{ProfileIDs: []int64{2}}, true).Once()
	for _, key := range []string{"mainagent", "planner", "worker"} {
		agents.EXPECT().GetAgentByKey(key).Return(nil, nil).Once()
	}
	s := &service{registry: registry, agents: agents}
	out, err := s.LLMResolution(t.Context(), "7")
	require.NoError(t, err)
	require.Equal(t, "task_chain", out.Worker.Source)
	require.Equal(t, "任务 LLM 配置链额度已耗尽", out.Worker.Reason)
}

func TestTaskRoleReadsCurrentModelAndNameTogether(t *testing.T) {
	for _, name := range []string{"", "active"} {
		agents := mockdb.NewMockAgentStore(t)
		profiles := mockdb.NewMockLLMStore(t)
		agents.EXPECT().GetAgentByKey("planner").Return(nil, nil).Once()
		profiles.EXPECT().ActiveProfile().Return(nil, nil).Once()
		models := mockruntime.NewMockModelRuntime(t)
		models.EXPECT().Current().Return(dto.ModelConfig{Model: "environment-model"}, name, true).Once()
		s := &service{agents: agents, profiles: profiles, providers: models}
		got, err := s.resolveTaskRoleLLM(taskruntime.LLMState{}, "planner")
		require.NoError(t, err)
		if name == "" {
			name = "全局配置"
		}
		require.Equal(t, dto.TaskLLMResolution{Name: name, Model: "environment-model", Format: "anthropic", Source: "environment", Available: true}, got)
	}
}
