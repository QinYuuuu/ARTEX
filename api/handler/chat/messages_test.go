package chat

import (
	"net/http/httptest"
	"strings"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/require"
)

func TestSendPreservesInputAndResponses(t *testing.T) {
	for _, tt := range []struct {
		result dto.ChatResult
		status int
		body   string
	}{
		{dto.ChatResult{Accepted: true, Mode: "llm"}, 202, `{"status":"accepted","mode":"llm"}`},
		{dto.ChatResult{Reply: "", Mode: "rule"}, 200, `{"reply":"","mode":"rule"}`},
	} {
		t.Run(tt.result.Mode, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/api/chat?task=active", strings.NewReader(`{"message":" hello ","agent_message":"untrusted","attachments":[{"name":"a.txt","path":"uploads/a.txt","size":3}],"seg":0}`))
			service := mockcomponent.NewMockChat(t)
			service.EXPECT().Prepare(r.Context(), "active").Return("7", nil).Once()
			mentions := mockcomponent.NewMockChatMentions(t)
			mentions.EXPECT().Compose(r.Context(), " hello ").Return("expanded", nil).Once()
			seg := 0
			service.EXPECT().Send(r.Context(), "7", dto.ChatInput{
				Message: " hello ", Seg: &seg, Attachments: []dto.ChatAttachment{{Name: "a.txt", Path: "uploads/a.txt", Size: 3}},
			}, "expanded").Return(tt.result, nil).Once()
			w := httptest.NewRecorder()
			(&Handler{chat: service, mentions: mentions}).Send(w, r)
			require.Equal(t, tt.status, w.Code)
			require.Equal(t, "application/json", w.Header().Get("Content-Type"))
			require.JSONEq(t, tt.body, w.Body.String())
		})
	}
}

func TestSendRejectsInvalidReferenceBeforeSubmission(t *testing.T) {
	r := httptest.NewRequest("POST", "/api/chat", strings.NewReader(`{"message":"@[资产#42]"}`))
	service := mockcomponent.NewMockChat(t)
	mentions := mockcomponent.NewMockChatMentions(t)
	service.EXPECT().Prepare(r.Context(), "").Return("7", nil).Once()
	mentions.EXPECT().Compose(r.Context(), "@[资产#42]").Return("", apperrors.New(apperrors.Invalid, "引用不存在")).Once()
	w := httptest.NewRecorder()
	(&Handler{chat: service, mentions: mentions}).Send(w, r)
	require.Equal(t, 400, w.Code)
	require.JSONEq(t, `{"error":"引用不存在"}`, w.Body.String())
}

func TestSendChecksTaskBeforeDecoding(t *testing.T) {
	for _, tt := range []struct {
		err    error
		status int
		body   string
	}{
		{apperrors.New(apperrors.NotFound, "no active task"), 404, `{"error":"no active task"}`},
		{apperrors.New(apperrors.Conflict, "deleting"), 409, `{"error":"deleting"}`},
		{nil, 400, `{"error":"unexpected EOF"}`},
	} {
		r := httptest.NewRequest("POST", "/api/chat", strings.NewReader("{"))
		service := mockcomponent.NewMockChat(t)
		service.EXPECT().Prepare(r.Context(), "").Return("7", tt.err).Once()
		w := httptest.NewRecorder()
		(&Handler{chat: service}).Send(w, r)
		require.Equal(t, tt.status, w.Code)
		require.JSONEq(t, tt.body, w.Body.String())
	}
}

func TestChatStatusAndStop(t *testing.T) {
	for _, running := range []bool{false, true} {
		r := httptest.NewRequest("GET", "/", nil)
		r.SetPathValue("id", "7")
		service := mockcomponent.NewMockChat(t)
		service.EXPECT().Status(r.Context(), "7").Return(running, nil).Once()
		w := httptest.NewRecorder()
		(&Handler{chat: service}).Status(w, r)
		require.Equal(t, 200, w.Code)
		want := `{"running":false}`
		if running {
			want = `{"running":true}`
		}
		require.JSONEq(t, want, w.Body.String())
	}
	for _, status := range []string{"idle", "stopping"} {
		r := httptest.NewRequest("POST", "/", nil)
		r.SetPathValue("id", "7")
		service := mockcomponent.NewMockChat(t)
		service.EXPECT().Stop(r.Context(), "7").Return(status, nil).Once()
		w := httptest.NewRecorder()
		(&Handler{chat: service}).Stop(w, r)
		require.Equal(t, 200, w.Code)
		require.JSONEq(t, `{"status":"`+status+`"}`, w.Body.String())
	}
}
