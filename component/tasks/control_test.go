package tasks

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	legacy "github.com/Autumn-27/artex/internal/compat/tasks"
	"github.com/stretchr/testify/require"
)

func controlRuntime() *legacy.Bindings {
	return &legacy.Bindings{
		GetFunc:        func(string) *dto.Task { return &dto.Task{ID: "7"} },
		TaskExistsFunc: func(id string) bool { return id == "7" },
		BeginOperationFunc: func(string) (func(), bool) {
			return func() {}, true
		},
		ControlTaskFunc: func(id, action string) (dto.TaskControlResult, error) {
			return dto.TaskControlResult{ID: id, Status: action}, nil
		},
		ControlIntentFunc: func(context.Context, string, int64, string, string, string) (dto.IntentControlResult, error) {
			return dto.IntentControlResult{ID: 9, State: "paused"}, nil
		},
		RerunIntentFunc: func(_ context.Context, id string, iid int64) (dto.IntentRerunResult, error) {
			return dto.IntentRerunResult{ID: id, Reopened: iid}, nil
		},
		RerunBlockedFunc: func(_ context.Context, id string) (dto.IntentRerunResult, error) {
			return dto.IntentRerunResult{ID: id, Reopened: 2}, nil
		},
		SendWorkerMessageFunc: func(_ context.Context, id string, iid int64, message, requestID string) (dto.WorkerMessageResult, error) {
			return dto.WorkerMessageResult{ID: iid, State: "running", Accepted: true, RequestID: requestID}, nil
		},
	}
}

func TestControlBatchDedupesAndLimits(t *testing.T) {
	runtime := controlRuntime()
	s := &service{runtime: *runtime}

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
	runtime := controlRuntime()
	s := &service{runtime: *runtime}
	release, err := s.PrepareControlIntent(t.Context(), "7")
	require.NoError(t, err)
	release()

	runtime.BeginOperationFunc = func(string) (func(), bool) { return nil, false }
	s.runtime = *runtime
	_, err = s.PrepareControlIntent(t.Context(), "7")
	require.EqualError(t, err, "任务正在删除，无法控制意图")
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Conflict, app.Kind)
}

func TestRerunIntentKeepsNonPositiveIDs(t *testing.T) {
	runtime := controlRuntime()
	s := &service{runtime: *runtime}
	out, err := s.RerunIntent(t.Context(), "7", "0")
	require.NoError(t, err)
	require.Zero(t, out.Reopened)
	_, err = s.RerunIntent(t.Context(), "7", "x")
	require.EqualError(t, err, "bad intent id")
}

func TestSendWorkerMessageValidation(t *testing.T) {
	s := &service{runtime: *controlRuntime()}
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
	out, err := s.SendWorkerMessage(t.Context(), "7", 9, dto.WorkerMessageInput{Message: "  hi  ", RequestID: "abc-1"})
	require.NoError(t, err)
	require.Equal(t, "running", out.State)
}
