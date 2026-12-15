package task

import (
	"context"
	"errors"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

type controlHandle struct {
	fixtureHandle
	state     LifecycleState
	llm       LLMState
	cancelled []string
}

func (h *controlHandle) LifecycleState() LifecycleState { return h.state }
func (h *controlHandle) Lifecycle() Lifecycle {
	return Lifecycle{Status: h.state.Status, Paused: h.state.Paused, Queued: h.state.Queued}
}
func (h *controlHandle) ApplyLifecycle(state Lifecycle) {
	h.state.Status, h.state.Paused, h.state.Queued = state.Status, state.Paused, state.Queued
}
func (h *controlHandle) TaskLLMState() LLMState         { return h.llm }
func (h *controlHandle) SetTaskLLMState(state LLMState) { h.llm = state }
func (h *controlHandle) NotifyCancelled(iid int64, summary, reason string) {
	h.cancelled = append(h.cancelled, summary+"/"+reason)
}

type controlEngine struct {
	lifecycleRunner
	queryEngine
	deleting, paused, settling bool
	pauses                     []PauseCause
	resumes                    int
	worked                     string
	detached                   string
	cancelledSide              bool
	activity                   dto.Activity
}

func (e *controlEngine) IsDeleting(string) bool { return e.deleting }
func (e *controlEngine) IsPaused(string) bool   { return e.paused }
func (e *controlEngine) Settling(string) bool   { return e.settling }
func (e *controlEngine) Pause(_ string, cause PauseCause) {
	e.pauses = append(e.pauses, cause)
}
func (e *controlEngine) Resume(Handle) { e.resumes++ }
func (e *controlEngine) ControlWork(_ context.Context, _ int64, action string) error {
	e.worked = action
	return nil
}
func (e *controlEngine) RunDetachedIntent(_ context.Context, _ Handle, _ int64, _, _, agentMessage string) error {
	e.detached = agentMessage
	return nil
}
func (e *controlEngine) CancelWorkerSide(string, int64, int64) { e.cancelledSide = true }
func (e *controlEngine) EmitActivity(Handle, Activity) dto.Activity {
	return e.activity
}
func (e *controlEngine) Touch(Handle) {}

type controlScheduler struct {
	reconciled int
}

func (s *controlScheduler) Reconcile() { s.reconciled++ }

func controlRegistry(t *testing.T, task *controlHandle) (*taskRegistry, *controlEngine, *controlScheduler, *mockdb.MockTaskStore) {
	t.Helper()
	engine := &controlEngine{lifecycleRunner: lifecycleRunner{begin: func(string) (func(), bool) { return func() {}, true }}}
	scheduler := &controlScheduler{}
	store := mockdb.NewMockTaskStore(t)
	registry := &taskRegistry{execution: &execution{
		Engine:           engine,
		RequestReconcile: scheduler.Reconcile,
		Drain:            drain{Chat: drainChat{}},
		Admission:        lifecycleAdmission{},
	}}
	registry.Write(func(w Writer) { w.Put(task); w.SetActive(task.TaskID()) })
	return registry, engine, scheduler, store
}

func allowControl(LifecycleState) error { return nil }

func TestPauseTaskCommitsThenPublishesAndReconciles(t *testing.T) {
	task := &controlHandle{fixtureHandle: "7", state: LifecycleState{Status: "running", Queued: true}}
	registry, engine, scheduler, store := controlRegistry(t, task)
	store.EXPECT().ApplyTaskPause(int64(7)).Return("", nil).Once()
	err := registry.CommitPause("7", PauseByUser, allowControl, store.ApplyTaskPause)
	require.NoError(t, err)
	require.Equal(t, []PauseCause{PauseByUser}, engine.pauses)
	store.AssertNumberOfCalls(t, "ApplyTaskPause", 1)
	require.Equal(t, LifecycleState{Status: "running", Paused: true}, task.LifecycleState())
	require.Equal(t, 1, scheduler.reconciled)
}

func TestPauseTaskCompensatesWhenCommitFails(t *testing.T) {
	task := &controlHandle{fixtureHandle: "7"}
	registry, engine, scheduler, store := controlRegistry(t, task)
	failure := errors.New("pause failed")
	store.EXPECT().ApplyTaskPause(int64(7)).Return("", failure).Once()
	err := registry.CommitPause("7", PauseByUser, allowControl, store.ApplyTaskPause)
	require.ErrorIs(t, err, failure)
	require.False(t, task.LifecycleState().Paused)
	require.Equal(t, 1, engine.resumes)
	require.Zero(t, scheduler.reconciled)
}

func TestPauseTaskKeepsExistingEnginePause(t *testing.T) {
	task := &controlHandle{fixtureHandle: "7"}
	registry, engine, _, store := controlRegistry(t, task)
	engine.paused = true
	store.EXPECT().ApplyTaskPause(int64(7)).Return("", errors.New("pause failed")).Once()
	err := registry.CommitPause("7", PauseByUser, allowControl, store.ApplyTaskPause)
	require.Error(t, err)
	require.Zero(t, engine.resumes, "an already paused engine must not be resumed by compensation")
}

func TestControlValidationUnderAdmissionLock(t *testing.T) {
	h := admissionTask(dto.TaskInfo{ID: "7"}, LifecycleSnapshot{Status: "done", Paused: true})
	s, store, _ := admissionFixture(t, h)
	r := s.Runs.Registry.(*taskRegistry)
	engine := s.engine.(*controlEngine)
	r.execution = &execution{Engine: engine, Admission: s, Drain: drain{Chat: drainChat{}}, RequestReconcile: func() { t.Fatal("unexpected reconcile") }}
	rejected := errors.New("rejected")
	validate := func(state LifecycleState) error {
		require.Equal(t, LifecycleState{Status: "done", Terminal: true, Paused: true}, state)
		require.False(t, r.state().admissionMu.TryLock())
		require.EqualValues(t, 1, s.Runs.InflightCount("7"))
		return rejected
	}
	require.ErrorIs(t, r.CommitPause("7", PauseByUser, validate, store.ApplyTaskPause), rejected)
	_, err := r.ResumePaused("7", validate)
	require.ErrorIs(t, err, rejected)
	require.Empty(t, engine.pauses)
	require.Zero(t, s.Runs.InflightCount("7"))
}

func TestWorkerGatePreservesConflictOrder(t *testing.T) {
	task := &controlHandle{fixtureHandle: "7", state: LifecycleState{Queued: true}}
	registry, engine, _, _ := controlRegistry(t, task)
	engine.deleting = true
	err := registry.WorkerGate("7")
	require.Equal(t, apperrors.New(apperrors.Conflict, "任务正在删除，无法向 Worker 发送消息"), err)

	engine.deleting = false
	err = registry.WorkerGate("7")
	require.Equal(t, apperrors.New(apperrors.Conflict, "排队中的任务无法向 Worker 发送消息"), err)

	engine.paused = true
	err = registry.WorkerGate("7")
	require.Equal(t, apperrors.New(apperrors.Conflict, "任务已暂停，请先恢复任务再向 Worker 发送消息"), err)
}

func TestWorkerGateRejectsSettlingAndMissing(t *testing.T) {
	task := &controlHandle{fixtureHandle: "7"}
	registry, engine, _, _ := controlRegistry(t, task)
	engine.settling = true
	require.Equal(t, apperrors.New(apperrors.Conflict, "任务正在收尾，无法向 Worker 发送消息"), registry.WorkerGate("7"))
	_, err := registry.ResumePaused("missing", allowControl)
	require.EqualError(t, err, "task not found")
}

func TestLLMStatePublicationAndActivity(t *testing.T) {
	task := &controlHandle{fixtureHandle: "7"}
	registry, engine, _, _ := controlRegistry(t, task)
	profile := int64(4)
	registry.CommitTaskLLMState("7", LLMState{ProfileIDs: []int64{4}, ActiveID: &profile})
	state, ok := registry.TaskLLMState("7")
	require.True(t, ok)
	require.Equal(t, []int64{4}, state.ProfileIDs)
	require.Equal(t, &profile, state.ActiveID)

	engine.activity = dto.Activity{Kind: "llm_switch"}
	out, err := registry.EmitActivity("7", Activity{Kind: "llm_switch"})
	require.NoError(t, err)
	require.Equal(t, "llm_switch", out.Kind)
	_, err = registry.EmitActivity("missing", Activity{})
	require.Equal(t, apperrors.New(apperrors.NotFound, "task not found"), err)
}

func TestExecutionBindingRequiresControlResources(t *testing.T) {
	control := func() execution {
		return execution{
			Context:          context.Background(),
			Recovery:         mockcomponent.NewMockTaskRecovery(t),
			Intents:          mockcomponent.NewMockTaskIntents(t),
			Admission:        lifecycleAdmission{},
			Engine:           &controlEngine{},
			RequestReconcile: func() {},
			EvictAgents:      func(string) {},
			Drain: drain{
				Chat: drainChat{}, Runs: newRuns(),
				SideQuestions: func(context.Context, string) error { return nil },
			},
		}
	}
	for _, tc := range []struct {
		name string
		edit func(*execution)
	}{
		{"recovery", func(e *execution) { e.Recovery = nil }},
		{"intents", func(e *execution) { e.Intents = nil }},
		{"engine", func(e *execution) { e.Engine = nil }},
		{"scheduler", func(e *execution) { e.RequestReconcile = nil }},
		{"chat", func(e *execution) { e.Drain.Chat = nil }},
		{"runs", func(e *execution) { e.Drain.Runs = nil }},
		{"admission", func(e *execution) { e.Admission = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exec := control()
			tc.edit(&exec)
			_, err := bindExecution(&config.Config{RuntimeID: t.Name()}, &taskRegistry{}, exec)
			require.ErrorContains(t, err, "task execution resources are incomplete")
		})
	}
}

func TestLLMRecoveryUsesLiveNonterminalTask(t *testing.T) {
	h := &controlHandle{fixtureHandle: "7", state: LifecycleState{Paused: true}}
	r, _, _, _ := controlRegistry(t, h)
	require.Equal(t, []string{"7"}, r.OrderedIDs())
	require.True(t, r.CommitTaskLLMState("7", LLMState{ChainRevision: 7}))
	exp, state, ok := r.LLMRecoveryTarget("7")
	require.True(t, ok)
	require.EqualValues(t, 70, exp)
	require.EqualValues(t, 7, state.ChainRevision)
	h.state.Terminal = true
	_, _, ok = r.LLMRecoveryTarget("7")
	require.False(t, ok)
	r.Forget("7", 7)
	require.False(t, r.CommitTaskLLMState("7", LLMState{}))
	_, _, ok = r.LLMRecoveryTarget("7")
	require.False(t, ok)
}

func TestOrchestratorPauseCancelsChatOnlyAfterCommit(t *testing.T) {
	h := &controlHandle{fixtureHandle: "7", state: LifecycleState{Status: "running"}}
	r, engine, scheduler, store := controlRegistry(t, h)
	var causes []error
	r.execution.Drain.Chat = drainChat{cancel: func(id string, cause error) {
		require.Equal(t, "7", id)
		require.True(t, h.LifecycleState().Paused)
		causes = append(causes, cause)
	}}
	store.EXPECT().ApplyTaskPause(int64(7)).Return("", errors.New("pause failed")).Once()
	err := r.CommitPause("7", PauseByOrchestrator, allowControl, store.ApplyTaskPause)
	require.Error(t, err)
	require.Empty(t, causes)
	store.EXPECT().ApplyTaskPause(int64(7)).Return("", nil).Once()
	err = r.CommitPause("7", PauseByOrchestrator, allowControl, store.ApplyTaskPause)
	require.NoError(t, err)
	require.Equal(t, []PauseCause{PauseByOrchestrator, PauseByOrchestrator}, engine.pauses)
	require.Equal(t, []error{apperrors.AbortChatPausedWithTask}, causes)
	require.Equal(t, 1, scheduler.reconciled)
}
