package tasks

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	mockruntime "github.com/Autumn-27/artex/_mocks/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/require"
)

func TestControlBatchDedupesAndLimits(t *testing.T) {
	runtime := mockruntime.NewMockLegacyTaskRuntime(t)
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().Exists("7").Return(true).Once()
	registry.EXPECT().Exists("8").Return(false).Once()
	runtime.EXPECT().ControlTask("7", "pause").Return(dto.TaskControlResult{ID: "7", Status: "pause"}, nil).Once()
	s := &service{runtime: runtime, registry: registry}

	out, err := s.ControlBatch(t.Context(), dto.TaskControlBatchInput{
		TaskIDs: []string{" 0007 ", "7", " x ", "x", "8"}, Action: "pause",
	})
	require.NoError(t, err)
	require.Equal(t, []dto.TaskControlBatchItem{
		{ID: "7", OK: true, Status: "pause"},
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
	registry.EXPECT().BeginOperation("7").Return(func() {}, true).Once()
	s := &service{registry: registry}
	release, err := s.PrepareControlIntent(t.Context(), "7")
	require.NoError(t, err)
	release()

	registry.EXPECT().BeginOperation("7").Return(nil, false).Once()
	_, err = s.PrepareControlIntent(t.Context(), "7")
	require.EqualError(t, err, "任务正在删除，无法控制意图")
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Conflict, app.Kind)
}

func TestRerunIntentKeepsNonPositiveIDs(t *testing.T) {
	runtime := mockruntime.NewMockLegacyTaskRuntime(t)
	registry := registryWithTask(t, "7")
	released := 0
	registry.EXPECT().BeginOperation("7").Return(func() { released++ }, true).Once()
	runtime.EXPECT().RerunIntent(t.Context(), "7", int64(0)).Return(dto.IntentRerunResult{ID: "7"}, nil).Once()
	s := &service{runtime: runtime, registry: registry}
	out, err := s.RerunIntent(t.Context(), "7", "0")
	require.NoError(t, err)
	require.Zero(t, out.Reopened)
	require.Equal(t, 1, released)
	_, err = s.RerunIntent(t.Context(), "7", "x")
	require.EqualError(t, err, "bad intent id")
}

func TestRerunBlockedReleasesOperationOnFailure(t *testing.T) {
	runtime := mockruntime.NewMockLegacyTaskRuntime(t)
	registry := registryWithTask(t, "7")
	s := &service{runtime: runtime, registry: registry}
	released := 0
	registry.EXPECT().BeginOperation("7").Return(func() { released++ }, true).Once()
	failure := errors.New("rerun failed")
	runtime.EXPECT().RerunBlocked(t.Context(), "7").Return(dto.IntentRerunResult{}, failure).Once()
	_, err := s.RerunBlocked(t.Context(), "7")
	require.ErrorIs(t, err, failure)
	require.Equal(t, 1, released)
}

func TestSendWorkerMessageValidation(t *testing.T) {
	runtime := mockruntime.NewMockLegacyTaskRuntime(t)
	registry := registryWithTask(t, "7")
	s := &service{runtime: runtime, registry: registry}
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
	runtime.EXPECT().SendWorkerMessage(t.Context(), "7", int64(9), "hi", "abc-1").Return(dto.WorkerMessageResult{ID: 9, State: "running", Accepted: true, RequestID: "abc-1"}, nil).Once()
	out, err := s.SendWorkerMessage(t.Context(), "7", 9, dto.WorkerMessageInput{Message: "  hi  ", RequestID: "abc-1"})
	require.NoError(t, err)
	require.Equal(t, "running", out.State)
}
