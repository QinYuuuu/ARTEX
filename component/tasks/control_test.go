package tasks

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestControlBatchDedupesAndLimits(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	scheduler := mockruntime.NewMockTaskScheduler(t)
	registry.EXPECT().Exists("7").Return(true).Once()
	registry.EXPECT().Exists("8").Return(false).Once()
	scheduler.EXPECT().CommitPause("7", taskruntime.PauseByUser).Return(nil).Once()
	s := &service{registry: registry, scheduler: scheduler}

	out, err := s.ControlBatch(t.Context(), dto.TaskControlBatchInput{
		TaskIDs: []string{" 0007 ", "7", " x ", "x", "8"}, Action: "pause",
	})
	require.NoError(t, err)
	require.Equal(t, []dto.TaskControlBatchItem{
		{ID: "7", OK: true, Status: "paused"},
		{ID: "x", Error: "bad task id"},
		{ID: "8", Error: "task not found"},
	}, out.Items)

	repeated := make([]string, maxControlBatchIDs+1)
	for i := range repeated {
		repeated[i] = "missing"
	}
	out, err = s.ControlBatch(t.Context(), dto.TaskControlBatchInput{TaskIDs: repeated, Action: "pause"})
	require.NoError(t, err)
	require.Len(t, out.Items, 1)

	unique := make([]string, maxControlBatchIDs+1)
	for i := range unique {
		unique[i] = fmt.Sprintf("missing-%d", i)
	}
	_, err = s.ControlBatch(t.Context(), dto.TaskControlBatchInput{TaskIDs: unique, Action: "pause"})
	require.EqualError(t, err, "task_ids 数量必须为 1-100")
	_, err = s.ControlBatch(t.Context(), dto.TaskControlBatchInput{TaskIDs: []string{"7"}, Action: "drop"})
	require.EqualError(t, err, "action must be pause|resume")
}

func TestPrepareControlIntentPrecedesParse(t *testing.T) {
	registry := registryWithTask(t, "7")
	engine := mockruntime.NewMockEngine(t)
	engine.EXPECT().BeginOperation("7").Return(func() {}, true).Once()
	s := &service{registry: registry, engine: engine}
	release, err := s.PrepareControlIntent(t.Context(), "7")
	require.NoError(t, err)
	release()

	engine.EXPECT().BeginOperation("7").Return(nil, false).Once()
	_, err = s.PrepareControlIntent(t.Context(), "7")
	require.EqualError(t, err, "任务正在删除，无法控制意图")
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Conflict, app.Kind)
}

func TestRerunIntentDelegatesParsedID(t *testing.T) {
	registry := registryWithTask(t, "7")
	engine := mockruntime.NewMockEngine(t)
	scheduler := mockruntime.NewMockTaskScheduler(t)
	store := mockdb.NewMockExplorationNodeStore(t)
	released := 0
	engine.EXPECT().BeginOperation("7").Return(func() { released++ }, true).Once()
	registry.EXPECT().ExplorationID("7").Return(70, true).Once()
	scheduler.EXPECT().Admit("7", "resume").Return(true, nil).Once()
	store.EXPECT().GetNode(int64(70), int64(0)).Return(&db.Node{ID: 0, Kind: db.KindIntent}, nil).Once()
	store.EXPECT().ReopenIntent(int64(70), int64(0)).Return(true, nil).Once()
	s := &service{registry: registry, engine: engine, scheduler: scheduler, nodes: store}
	out, err := s.RerunIntent(t.Context(), "7", "0")
	require.NoError(t, err)
	require.Equal(t, dto.IntentRerunResult{ID: "7", Queued: true}, out)
	require.Equal(t, 1, released)
	_, err = s.RerunIntent(t.Context(), "7", "x")
	require.EqualError(t, err, "bad intent id")
}

func TestRerunIntentRejectsNonReopenableState(t *testing.T) {
	registry := registryWithTask(t, "7")
	engine := mockruntime.NewMockEngine(t)
	engine.EXPECT().BeginOperation("7").Return(func() {}, true).Once()
	registry.EXPECT().ExplorationID("7").Return(70, true).Once()
	store := mockdb.NewMockExplorationNodeStore(t)
	store.EXPECT().GetNode(int64(70), int64(9)).Return(&db.Node{ID: 9, Kind: db.KindIntent, State: "open"}, nil).Once()
	store.EXPECT().ReopenIntent(int64(70), int64(9)).Return(false, nil).Once()
	s := &service{registry: registry, engine: engine, nodes: store}
	_, err := s.RerunIntent(t.Context(), "7", "9")
	require.Equal(t, apperrors.New(apperrors.Conflict, "该意图不是可重跑状态(仅 blocked/exhausted/stopped 可重跑)"), err)
}

func TestRerunIntentRestoresBlockedReasonWhenAdmissionFails(t *testing.T) {
	registry := registryWithTask(t, "7")
	engine := mockruntime.NewMockEngine(t)
	scheduler := mockruntime.NewMockTaskScheduler(t)
	store := mockdb.NewMockExplorationNodeStore(t)
	released := 0
	engine.EXPECT().BeginOperation("7").Return(func() { released++ }, true).Once()
	registry.EXPECT().ExplorationID("7").Return(70, true).Once()
	store.EXPECT().GetNode(int64(70), int64(9)).Return(&db.Node{ID: 9, Kind: db.KindIntent, State: "blocked", BlockedReason: "network_unavailable"}, nil).Once()
	store.EXPECT().ReopenIntent(int64(70), int64(9)).Return(true, nil).Once()
	failure := errors.New("admission failed")
	scheduler.EXPECT().Admit("7", "resume").Return(false, failure).Once()
	store.EXPECT().SetIntentBlockedReason(int64(70), int64(9), "network_unavailable").Return(nil).Once()
	s := &service{registry: registry, engine: engine, scheduler: scheduler, nodes: store}
	_, err := s.RerunIntent(t.Context(), "7", "9")
	require.ErrorIs(t, err, failure)
	require.Equal(t, 1, released)
}

func TestRerunBlockedReleasesOperationOnFailure(t *testing.T) {
	registry := registryWithTask(t, "7")
	engine := mockruntime.NewMockEngine(t)
	store := mockdb.NewMockExplorationNodeStore(t)
	released := 0
	engine.EXPECT().BeginOperation("7").Return(func() { released++ }, true).Once()
	registry.EXPECT().ExplorationID("7").Return(70, true).Once()
	failure := errors.New("rerun failed")
	store.EXPECT().ListByKind(int64(70), db.KindIntent, 1000000).Return(nil, failure).Once()
	s := &service{registry: registry, engine: engine, nodes: store}
	_, err := s.RerunBlocked(t.Context(), "7")
	require.ErrorIs(t, err, failure)
	require.Equal(t, 1, released)
}

func TestRerunBlockedSkipsAdmissionWhenNothingReopened(t *testing.T) {
	registry := registryWithTask(t, "7")
	engine := mockruntime.NewMockEngine(t)
	store := mockdb.NewMockExplorationNodeStore(t)
	engine.EXPECT().BeginOperation("7").Return(func() {}, true).Once()
	registry.EXPECT().ExplorationID("7").Return(70, true).Once()
	store.EXPECT().ListByKind(int64(70), db.KindIntent, 1000000).Return([]*db.Node{{ID: 4, Kind: db.KindIntent, State: "open"}}, nil).Once()
	store.EXPECT().ReopenBlockedIntents(int64(70)).Return(int64(0), nil).Once()
	s := &service{registry: registry, engine: engine, nodes: store}
	out, err := s.RerunBlocked(t.Context(), "7")
	require.NoError(t, err)
	require.Equal(t, dto.IntentRerunResult{ID: "7"}, out)
}

func TestRerunBlockedRestoresIntentsWhenAdmissionFails(t *testing.T) {
	registry := registryWithTask(t, "7")
	engine := mockruntime.NewMockEngine(t)
	scheduler := mockruntime.NewMockTaskScheduler(t)
	store := mockdb.NewMockExplorationNodeStore(t)
	released := 0
	engine.EXPECT().BeginOperation("7").Return(func() { released++ }, true).Once()
	registry.EXPECT().ExplorationID("7").Return(70, true).Once()
	store.EXPECT().ListByKind(int64(70), db.KindIntent, 1000000).Return([]*db.Node{
		{ID: 3, Kind: db.KindIntent, State: "blocked", BlockedReason: "network_unavailable"},
		{ID: 4, Kind: db.KindIntent, State: "open"},
	}, nil).Once()
	store.EXPECT().ReopenBlockedIntents(int64(70)).Return(int64(1), nil).Once()
	failure := errors.New("admission failed")
	scheduler.EXPECT().Admit("7", "resume").Return(false, failure).Once()
	store.EXPECT().SetIntentBlockedReason(int64(70), int64(3), "network_unavailable").Return(nil).Once()
	s := &service{registry: registry, engine: engine, scheduler: scheduler, nodes: store}
	_, err := s.RerunBlocked(t.Context(), "7")
	require.ErrorIs(t, err, failure)
	require.Equal(t, 1, released)
}

func TestControlIntentResumesPausedIntent(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	store := mockdb.NewMockExplorationNodeStore(t)
	registry.EXPECT().ExplorationID("7").Return(70, true).Once()
	store.EXPECT().GetNode(int64(70), int64(9)).Return(&db.Node{ID: 9, Kind: db.KindIntent, State: "paused"}, nil).Once()
	store.EXPECT().CompareAndSetIntentState(int64(70), int64(9), "paused", "open").Return(true, nil).Once()
	registry.EXPECT().Notify("7").Once()
	s := &service{registry: registry, nodes: store}
	out, err := s.ControlIntent(t.Context(), "7", 9, dto.IntentControlInput{Action: "resume"})
	require.NoError(t, err)
	require.Equal(t, dto.IntentControlResult{ID: 9, State: "open"}, out)
}

func TestControlIntentCancelHardDeletesAndNotifies(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	engine := mockruntime.NewMockEngine(t)
	store := mockdb.NewMockExplorationNodeStore(t)
	registry.EXPECT().ExplorationID("7").Return(70, true).Once()
	store.EXPECT().GetNode(int64(70), int64(9)).Return(&db.Node{
		ID: 9, Kind: db.KindIntent, State: "running", Payload: []byte(`{"summary":"方向"}`),
	}, nil).Once()
	engine.EXPECT().ControlWork(t.Context(), int64(9), "cancel").Return(nil).Once()
	store.EXPECT().CancelIntent(int64(70), int64(9)).Return(db.IntentCleanup{Intents: 1, Facts: 2, Findings: 3, Activities: 4}, nil).Once()
	side := mockruntime.NewMockSideRuntime(t)
	side.EXPECT().CancelWorker("7", int64(70), int64(9)).Once()
	engine.EXPECT().NotifyCancelled("7", int64(9), "方向", "错误方向").Once()
	s := &service{registry: registry, engine: engine, nodes: store, side: side}
	out, err := s.ControlIntent(t.Context(), "7", 9, dto.IntentControlInput{Action: "cancel", Reason: " 错误方向 ", Mode: "hard"})
	require.NoError(t, err)
	require.Empty(t, out.State)
	require.Equal(t, &dto.IntentCleanup{Intents: 1, Facts: 2, Findings: 3, Activities: 4}, out.Deleted)
}

func TestControlIntentRejectsInheritedNode(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	store := mockdb.NewMockExplorationNodeStore(t)
	registry.EXPECT().ExplorationID("7").Return(70, true).Once()
	store.EXPECT().GetNode(int64(70), int64(9)).Return(nil, nil).Once()
	store.EXPECT().GetNodeWithSources(int64(70), int64(9)).Return(&db.Node{ID: 9, Inherited: true}, nil).Once()
	s := &service{registry: registry, nodes: store}
	_, err := s.ControlIntent(t.Context(), "7", 9, dto.IntentControlInput{Action: "pause"})
	require.Equal(t, apperrors.New(apperrors.Conflict, "继承意图为只读，不能控制"), err)
}

func TestSendWorkerMessageRejectsNonPausedIntent(t *testing.T) {
	registry := registryWithTask(t, "7")
	engine := mockruntime.NewMockEngine(t)
	store := mockdb.NewMockExplorationNodeStore(t)
	engine.EXPECT().WorkerGate("7").Return(nil).Once()
	registry.EXPECT().ExplorationID("7").Return(70, true).Once()
	store.EXPECT().GetNode(int64(70), int64(9)).Return(&db.Node{ID: 9, Kind: db.KindIntent, State: "running"}, nil).Once()
	s := &service{registry: registry, engine: engine, nodes: store}
	_, err := s.SendWorkerMessage(t.Context(), "7", 9, dto.WorkerMessageInput{Message: "hi", RequestID: "r"})
	require.Equal(t, apperrors.New(apperrors.Conflict, "仅已暂停的 Worker 可以发送消息，请先暂停"), err)
}

func TestSendWorkerMessageValidation(t *testing.T) {
	registry := registryWithTask(t, "7")
	engine := mockruntime.NewMockEngine(t)
	s := &service{registry: registry, engine: engine}
	for _, tc := range []struct {
		in   dto.WorkerMessageInput
		want string
	}{
		{dto.WorkerMessageInput{RequestID: "r"}, "消息不能为空"},
		{dto.WorkerMessageInput{Message: strings.Repeat("任", 4001), RequestID: "r"}, "消息不能超过 4000 个字符"},
		{dto.WorkerMessageInput{Message: "m", RequestID: "bad id"}, "request_id 必须是 1-128 位字母、数字、-、_、. 或 :"},
	} {
		_, err := s.SendWorkerMessage(t.Context(), "7", 9, tc.in)
		require.EqualError(t, err, tc.want)
	}

	store := mockdb.NewMockExplorationNodeStore(t)
	engine.EXPECT().WorkerGate("7").Return(nil).Once()
	registry.EXPECT().ExplorationID("7").Return(70, true).Once()
	store.EXPECT().GetNode(int64(70), int64(9)).Return(&db.Node{ID: 9, Kind: db.KindIntent, State: "paused"}, nil).Once()
	engine.EXPECT().RunDetachedIntent(t.Context(), "7", int64(9), "abc-1", "hi", "hi").Return(nil).Once()
	s = &service{registry: registry, engine: engine, nodes: store}
	out, err := s.SendWorkerMessage(t.Context(), "7", 9, dto.WorkerMessageInput{Message: "  hi  ", RequestID: "abc-1"})
	require.NoError(t, err)
	require.Equal(t, "running", out.State)
}

func TestSendWorkerMessagePreparesReferencesBeforeStarting(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("invalid_reference=%v", fail), func(t *testing.T) {
			registry := registryWithTask(t, "7")
			engine := mockruntime.NewMockEngine(t)
			store := mockdb.NewMockExplorationNodeStore(t)
			mentions := mockcomponent.NewMockChatMentions(t)
			engine.EXPECT().WorkerGate("7").Return(nil).Once()
			registry.EXPECT().ExplorationID("7").Return(70, true).Once()
			store.EXPECT().GetNode(int64(70), int64(9)).Return(&db.Node{ID: 9, Kind: db.KindIntent, State: "paused"}, nil).Once()
			message := "请查看 @[资产#42]"
			var composeErr error
			if fail {
				composeErr = apperrors.New(apperrors.Invalid, "引用不存在")
			} else {
				engine.EXPECT().RunDetachedIntent(t.Context(), "7", int64(9), "request-1", message, "expanded reference").Return(nil).Once()
			}
			mentions.EXPECT().Compose(t.Context(), message).Return("expanded reference", composeErr).Once()
			s := &service{registry: registry, engine: engine, mentions: mentions, nodes: store}
			out, err := s.SendWorkerMessage(t.Context(), "7", 9, dto.WorkerMessageInput{Message: " " + message + " ", RequestID: "request-1"})
			if fail {
				require.Equal(t, composeErr, err)
			} else {
				require.NoError(t, err)
				require.True(t, out.Accepted)
			}
		})
	}
}

func TestTaskControlValidationAndResults(t *testing.T) {
	for _, tc := range []struct {
		name, action string
		conflict     error
		queued       bool
		want         dto.TaskControlResult
		failure      string
	}{
		{name: "pause terminal", action: "pause", conflict: taskruntime.ErrTaskTerminal, failure: "终态任务不能执行暂停"},
		{name: "already paused", action: "pause", conflict: taskruntime.ErrTaskAlreadyPaused, failure: "任务已经暂停"},
		{name: "pause queued", action: "pause", want: dto.TaskControlResult{ID: "7", Status: "paused", Paused: true}},
		{name: "resume terminal", action: "resume", conflict: taskruntime.ErrTaskTerminal, failure: "终态任务不能执行继续"},
		{name: "already running", action: "resume", conflict: taskruntime.ErrTaskNotPaused, failure: "仅已暂停的任务可以继续"},
		{name: "resume queued", action: "resume", queued: true, want: dto.TaskControlResult{ID: "7", Status: "queued", Queued: true}},
		{name: "resume running", action: "resume", want: dto.TaskControlResult{ID: "7", Status: "running"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := mockruntime.NewMockTaskRegistry(t)
			scheduler := mockruntime.NewMockTaskScheduler(t)
			registry.EXPECT().Exists("7").Return(true).Once()
			s := &service{registry: registry, scheduler: scheduler}
			if tc.action == "pause" {
				scheduler.EXPECT().CommitPause("7", taskruntime.PauseByUser).Return(tc.conflict).Once()
			} else {
				scheduler.EXPECT().ResumePaused("7").Return(tc.queued, tc.conflict).Once()
			}
			out, err := s.Control(t.Context(), "7", tc.action)
			if tc.failure != "" {
				require.Equal(t, apperrors.New(apperrors.Conflict, tc.failure), err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.want, out)
		})
	}
}

func TestOrchestratorPausePreservesCauseAndFailure(t *testing.T) {
	scheduler := mockruntime.NewMockTaskScheduler(t)
	failure := errors.New("pause failed")
	scheduler.EXPECT().CommitPause("7", taskruntime.PauseByOrchestrator).Return(failure).Once()
	s := &service{scheduler: scheduler}
	require.ErrorIs(t, s.PauseByOrchestrator("7"), failure)
}

func TestResumeIntentDoesNotNotifyAfterLostClaim(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	store := mockdb.NewMockExplorationNodeStore(t)
	registry.EXPECT().ExplorationID("7").Return(70, true).Once()
	store.EXPECT().GetNode(int64(70), int64(9)).Return(&db.Node{ID: 9, Kind: db.KindIntent, State: "paused"}, nil).Once()
	store.EXPECT().CompareAndSetIntentState(int64(70), int64(9), "paused", "open").Return(false, nil).Once()
	s := &service{registry: registry, nodes: store}
	_, err := s.ControlIntent(t.Context(), "7", 9, dto.IntentControlInput{Action: "resume"})
	require.Equal(t, apperrors.New(apperrors.Conflict, db.ErrIntentStateConflict.Error()+": 意图不再是 paused 状态"), err)
}
