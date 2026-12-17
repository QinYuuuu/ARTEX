package tasks

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestControlProtocol(t *testing.T) {
	c := mockcomponent.NewMockTasks(t)
	h := &Handler{tasks: c}
	c.EXPECT().CheckExists(mock.Anything, "7").Return(nil).Once()
	c.EXPECT().Control(mock.Anything, "7", "pause").Return(dto.TaskControlResult{}, apperrors.New(apperrors.Conflict, "任务正在删除，无法控制")).Once()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/tasks/7/control", strings.NewReader(`{"action":"pause"}`))
	r.SetPathValue("id", "7")
	h.Control(w, r)
	require.Equal(t, 409, w.Code)

	c.EXPECT().ControlBatch(mock.Anything, dto.TaskControlBatchInput{TaskIDs: []string{"7"}, Action: "pause"}).Return(dto.TaskControlBatchResult{Items: []dto.TaskControlBatchItem{{ID: "7", OK: true}}}, nil).Once()
	w = httptest.NewRecorder()
	h.ControlBatch(w, httptest.NewRequest(http.MethodPost, "/api/tasks/control/batch", strings.NewReader(`{"task_ids":["7"],"action":"pause"}`)))
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"items":[{"id":"7","ok":true}]}`, w.Body.String())
}

func TestControlIntentMissingTask(t *testing.T) {
	c := mockcomponent.NewMockTasks(t)
	h := &Handler{tasks: c}
	c.EXPECT().ControlIntent(mock.Anything, "missing", int64(1), dto.IntentControlInput{Action: "pause"}).Return(dto.IntentControlResult{}, apperrors.New(apperrors.NotFound, "task not found")).Once()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/tasks/missing/intents/1/control", strings.NewReader(`{"action":"pause"}`))
	r.SetPathValue("id", "missing")
	r.SetPathValue("iid", "1")
	h.ControlIntent(w, r)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.JSONEq(t, `{"error":"task not found"}`, w.Body.String())
}

func TestControlIntentProtocolPrecedence(t *testing.T) {
	c := mockcomponent.NewMockTasks(t)
	h := &Handler{tasks: c}
	c.EXPECT().ControlIntent(mock.Anything, "7", int64(9), dto.IntentControlInput{Action: "pause"}).Return(dto.IntentControlResult{}, apperrors.New(apperrors.Conflict, "任务正在删除，无法控制意图")).Once()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/tasks/7/intents/9/control", strings.NewReader(`{"action":"pause"}`))
	r.SetPathValue("id", "7")
	r.SetPathValue("iid", "9")
	h.ControlIntent(w, r)
	require.Equal(t, 409, w.Code)

	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/api/tasks/7/intents/x/control", strings.NewReader("{"))
	r.SetPathValue("id", "7")
	r.SetPathValue("iid", "x")
	h.ControlIntent(w, r)
	require.Equal(t, 400, w.Code)
	require.JSONEq(t, `{"error":"bad intent id"}`, w.Body.String())

	c.EXPECT().ControlIntent(mock.Anything, "7", int64(9), dto.IntentControlInput{Action: "pause"}).Return(dto.IntentControlResult{ID: 9, State: "paused"}, nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/api/tasks/7/intents/9/control", strings.NewReader(`{"action":"pause"}`))
	r.SetPathValue("id", "7")
	r.SetPathValue("iid", "9")
	h.ControlIntent(w, r)
	require.Equal(t, 200, w.Code)
}

func TestSendWorkerMessageProtocol(t *testing.T) {
	c := mockcomponent.NewMockTasks(t)
	h := &Handler{tasks: c}
	c.EXPECT().CheckExists(mock.Anything, "7").Return(nil).Once()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/tasks/7/intents/9/messages", strings.NewReader(`{"message":"`+strings.Repeat("a", maxWorkerMessageRequestSize)+`"}`))
	r.SetPathValue("id", "7")
	r.SetPathValue("iid", "9")
	h.SendWorkerMessage(w, r)
	require.Equal(t, 413, w.Code)

	c.EXPECT().CheckExists(mock.Anything, "7").Return(nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/api/tasks/7/intents/x/messages", nil)
	r.SetPathValue("id", "7")
	r.SetPathValue("iid", "x")
	h.SendWorkerMessage(w, r)
	require.Equal(t, 400, w.Code)

	c.EXPECT().CheckExists(mock.Anything, "7").Return(nil).Once()
	mentions := mockcomponent.NewMockChatMentions(t)
	h.mentions = mentions
	raw := dto.WorkerMessageInput{Message: " hi ", RequestID: "r"}
	prepared := dto.WorkerMessageInput{Message: "hi", RequestID: "r"}
	mock.InOrder(
		c.EXPECT().PrepareWorkerMessage(mock.Anything, "7", int64(9), raw).Return(prepared, nil).Once(),
		mentions.EXPECT().Compose(mock.Anything, "hi").Return("expanded", nil).Once(),
		c.EXPECT().SendWorkerMessage(mock.Anything, "7", int64(9), prepared, "expanded").Return(dto.WorkerMessageResult{ID: 9, State: "running", Accepted: true, RequestID: "r"}, nil).Once(),
	)
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/api/tasks/7/intents/9/messages", strings.NewReader(`{"message":" hi ","request_id":"r","agent_message":"untrusted"}`))
	r.SetPathValue("id", "7")
	r.SetPathValue("iid", "9")
	h.SendWorkerMessage(w, r)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"id":9,"state":"running","accepted":true,"request_id":"r"}`, w.Body.String())
}

func TestWorkerMessageStopsBeforeSubmission(t *testing.T) {
	for _, rejected := range []bool{true, false} {
		c := mockcomponent.NewMockTasks(t)
		mentions := mockcomponent.NewMockChatMentions(t)
		h := &Handler{tasks: c, mentions: mentions}
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"message":"@[资产#42]","request_id":"r"}`))
		r.SetPathValue("id", "7")
		r.SetPathValue("iid", "9")
		c.EXPECT().CheckExists(r.Context(), "7").Return(nil).Once()
		in := dto.WorkerMessageInput{Message: "@[资产#42]", RequestID: "r"}
		prepare := c.EXPECT().PrepareWorkerMessage(r.Context(), "7", int64(9), in)
		want := http.StatusBadRequest
		if rejected {
			prepare.Return(dto.WorkerMessageInput{}, apperrors.New(apperrors.Conflict, "worker running")).Once()
			want = http.StatusConflict
		} else {
			prepare.Return(in, nil).Once()
			mentions.EXPECT().Compose(r.Context(), in.Message).Return("", apperrors.New(apperrors.Invalid, "引用不存在")).Once()
		}
		w := httptest.NewRecorder()
		h.SendWorkerMessage(w, r)
		require.Equal(t, want, w.Code)
	}
}

func TestRerunProtocol(t *testing.T) {
	c := mockcomponent.NewMockTasks(t)
	h := &Handler{tasks: c}
	c.EXPECT().CheckExists(mock.Anything, "7").Return(nil).Once()
	c.EXPECT().RerunIntent(mock.Anything, "7", "9").Return(dto.IntentRerunResult{ID: "7", Reopened: 9}, nil).Once()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/tasks/7/intents/9/rerun", nil)
	r.SetPathValue("id", "7")
	r.SetPathValue("iid", "9")
	h.RerunIntent(w, r)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"id":"7","reopened":9,"queued":false}`, w.Body.String())

	c.EXPECT().CheckExists(mock.Anything, "7").Return(nil).Once()
	c.EXPECT().RerunBlocked(mock.Anything, "7").Return(dto.IntentRerunResult{ID: "7", Reopened: 2}, nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/api/tasks/7/intents/rerun-blocked", nil)
	r.SetPathValue("id", "7")
	h.RerunBlocked(w, r)
	require.Equal(t, 200, w.Code)
}
