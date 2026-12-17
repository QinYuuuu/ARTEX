package conversation

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func request(fn http.HandlerFunc, method, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/", strings.NewReader(body))
	r.SetPathValue("id", "007")
	r.SetPathValue("seq", "12")
	w := httptest.NewRecorder()
	fn(w, r)
	return w
}
func TestMutationProtocol(t *testing.T) {
	c := dto.Conversation{ID: 7, AgentKey: "auto", Title: "title"}
	for _, action := range []string{"create", "rename", "profile", "delete", "batch", "send", "stop", "detail"} {
		t.Run(action, func(t *testing.T) {
			m := mocks.NewMockConversation(t)
			h := &Handler{conversations: m}
			m.On("Ready", mock.Anything).Return(nil).Once()
			if action != "create" && action != "batch" {
				m.On("Get", mock.Anything, int64(7)).Return(c, nil).Once()
			}
			var fn http.HandlerFunc
			var body, want string
			code := 200
			switch action {
			case "create":
				fn = h.Create
				body = `{"agent_key":" auto ","title":" title ","llm_profile_id":9}`
				id := int64(9)
				m.On("Create", mock.Anything, dto.ConversationCreate{AgentKey: " auto ", Title: " title ", LLMProfileID: &id}).Return(c, nil).Once()
			case "rename":
				fn = h.Rename
				body = `{"pinned":false}`
				pinned := false
				m.On("Rename", mock.Anything, c, dto.ConversationPatch{Pinned: &pinned}).Return(c, nil).Once()
			case "profile":
				fn = h.UpdateProfile
				body = `{"llm_profile_id":null}`
				want = `{"ok":true}`
				m.On("UpdateProfile", mock.Anything, c, (*int64)(nil)).Return(nil).Once()
			case "delete":
				fn = h.Delete
				want = `{"deleted":7}`
				m.On("Delete", mock.Anything, c).Return(nil).Once()
			case "batch":
				fn = h.DeleteBatch
				body = `{"ids":[7,8,7]}`
				want = `{"items":[{"id":7,"ok":true},{"id":8,"ok":false,"error":"conversation not found"}]}`
				m.On("DeleteBatch", mock.Anything, []int64{7, 8, 7}).Return([]dto.ConversationDeleteItem{{ID: 7, OK: true}, {ID: 8, Error: "conversation not found"}}, nil).Once()
			case "send":
				mentions := mocks.NewMockChatMentions(t)
				h.mentions, h.applicationCtx = mentions, t.Context()
				mentions.EXPECT().Compose(t.Context(), "hi").Return("expanded", nil).Once()
				fn = h.Send
				body = `{"message":" hi ","attachments":[{"name":"x","path":"uploads/x","size":12}]}`
				want = `{"status":"accepted"}`
				code = 202
				m.On("Send", mock.Anything, c, dto.ChatInput{Message: " hi ", Attachments: []dto.ChatAttachment{{Name: "x", Path: "uploads/x", Size: 12}}}, "expanded").Return(nil).Once()
			case "stop":
				fn = h.Stop
				want = `{"status":"idle"}`
				m.On("Stop", mock.Anything, c).Return("idle", nil).Once()
			case "detail":
				fn = h.Detail
				want = `{"detail":""}`
				m.On("Detail", mock.Anything, c, int64(12)).Return("", nil).Once()
			}
			w := request(fn, "POST", body)
			require.Equal(t, code, w.Code, w.Body.String())
			require.Equal(t, "application/json", w.Header().Get("Content-Type"))
			if want != "" {
				require.JSONEq(t, want, w.Body.String())
			} else {
				require.Contains(t, w.Body.String(), `"id":7`)
				require.Contains(t, w.Body.String(), `"pinned":false`)
				require.NotContains(t, w.Body.String(), `llm_profile_id`)
			}
		})
	}
}

func TestUpdateProfileInvalidBinding(t *testing.T) {
	m := mocks.NewMockConversation(t)
	h := &Handler{conversations: m}
	c := dto.Conversation{ID: 7}
	profileID := int64(9)
	m.EXPECT().Ready(mock.Anything).Return(nil).Once()
	m.EXPECT().Get(mock.Anything, c.ID).Return(c, nil).Once()
	m.EXPECT().UpdateProfile(mock.Anything, c, &profileID).
		Return(apperrors.New(apperrors.Invalid, "指定的 LLM 配置不存在或未设置 API Key")).Once()

	w := request(h.UpdateProfile, http.MethodPatch, `{"llm_profile_id":9}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.JSONEq(t, `{"error":"指定的 LLM 配置不存在或未设置 API Key"}`, w.Body.String())
}

func TestSendMapsComponentFailures(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		kind          apperrors.Kind
		status        int
	}{
		{"empty", "消息不能为空", apperrors.Invalid, http.StatusBadRequest},
		{"reference", "引用不存在或类型不匹配", apperrors.Invalid, http.StatusBadRequest},
		{"model", "LLM 未就绪", apperrors.Unavailable, http.StatusServiceUnavailable},
		{"busy", "会话正在处理上一条消息", apperrors.Conflict, http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := mocks.NewMockConversation(t)
			h := &Handler{conversations: m}
			c := dto.Conversation{ID: 7}
			m.EXPECT().Ready(mock.Anything).Return(nil).Once()
			m.EXPECT().Get(mock.Anything, c.ID).Return(c, nil).Once()
			mentions := mocks.NewMockChatMentions(t)
			h.mentions, h.applicationCtx = mentions, t.Context()
			failure := apperrors.New(tc.kind, tc.message)
			body := `{"message":"hello"}`
			switch tc.name {
			case "empty":
				body = `{"message":" "}`
				m.EXPECT().Send(mock.Anything, c, dto.ChatInput{Message: " "}, "").Return(failure).Once()
			case "reference":
				mentions.EXPECT().Compose(t.Context(), "hello").Return("", failure).Once()
			default:
				mentions.EXPECT().Compose(t.Context(), "hello").Return("expanded", nil).Once()
				m.EXPECT().Send(mock.Anything, c, dto.ChatInput{Message: "hello"}, "expanded").Return(failure).Once()
			}
			w := request(h.Send, http.MethodPost, body)
			require.Equal(t, tc.status, w.Code)
			require.JSONEq(t, `{"error":"`+tc.message+`"}`, w.Body.String())
		})
	}
}

func TestListAndPagination(t *testing.T) {
	t.Run("empty list", func(t *testing.T) {
		m := mocks.NewMockConversation(t)
		h := &Handler{conversations: m}
		m.On("List", mock.Anything).Return([]dto.ConversationListItem{}, nil).Once()
		w := request(h.List, "GET", "")
		require.JSONEq(t, `{"conversations":[]}`, w.Body.String())
	})
	for _, tt := range []struct {
		query  string
		since  *int64
		before int64
		limit  int
	}{
		{"", nil, 0, 200}, {"?before=25&limit=3", nil, 25, 3}, {"?since=bad&before=5&limit=no", new(int64), 5, 200}, {"?limit=0", nil, 0, 0},
	} {
		t.Run(tt.query, func(t *testing.T) {
			m := mocks.NewMockConversation(t)
			h := &Handler{conversations: m}
			c := dto.Conversation{ID: 7}
			m.On("Ready", mock.Anything).Return(nil).Once()
			m.On("Get", mock.Anything, int64(7)).Return(c, nil).Once()
			m.On("Messages", mock.Anything, c, dto.ConversationMessageQuery{Since: tt.since, Before: tt.before, Limit: tt.limit}).Return(dto.ConversationMessages{Items: []dto.Activity{}, Cursor: 25, Running: true}, nil).Once()
			r := httptest.NewRequest("GET", "/"+tt.query, nil)
			r.SetPathValue("id", "7")
			w := httptest.NewRecorder()
			h.Messages(w, r)
			require.Equal(t, 200, w.Code)
			require.JSONEq(t, `{"items":[],"cursor":25,"running":true,"hasMore":false}`, w.Body.String())
		})
	}
}
func TestDecodingAndErrorPrecedence(t *testing.T) {
	for _, tt := range []struct {
		name, body string
		code       int
	}{
		{"malformed", "{", 400}, {"oversized", `{"title":"` + strings.Repeat("x", maxRequestBytes) + `"}`, 413},
	} {
		for _, action := range []string{"create", "rename"} {
			t.Run(action+"/"+tt.name, func(t *testing.T) {
				m := mocks.NewMockConversation(t)
				h := &Handler{conversations: m}
				m.On("Ready", mock.Anything).Return(nil).Once()
				fn, method := h.Create, http.MethodPost
				if action == "rename" {
					m.On("Get", mock.Anything, int64(7)).Return(dto.Conversation{ID: 7}, nil).Once()
					fn, method = h.Rename, http.MethodPatch
				}
				w := request(fn, method, tt.body)
				require.Equal(t, tt.code, w.Code)
			})
		}
	}
	t.Run("unavailable before path and JSON", func(t *testing.T) {
		m := mocks.NewMockConversation(t)
		h := &Handler{conversations: m}
		m.On("Ready", mock.Anything).Return(apperrors.New(apperrors.Unavailable, "offline")).Once()
		r := httptest.NewRequest("PATCH", "/", strings.NewReader("{"))
		r.SetPathValue("id", "bad")
		w := httptest.NewRecorder()
		h.Rename(w, r)
		require.Equal(t, 503, w.Code)
	})
	t.Run("missing before JSON", func(t *testing.T) {
		m := mocks.NewMockConversation(t)
		h := &Handler{conversations: m}
		m.On("Ready", mock.Anything).Return(nil).Once()
		m.On("Get", mock.Anything, int64(7)).Return(dto.Conversation{}, apperrors.New(apperrors.NotFound, "conversation not found")).Once()
		w := request(h.Send, "POST", "{")
		require.Equal(t, 404, w.Code)
	})
	t.Run("message has no metadata cap", func(t *testing.T) {
		m := mocks.NewMockConversation(t)
		h := &Handler{conversations: m}
		c := dto.Conversation{ID: 7}
		m.On("Ready", mock.Anything).Return(nil).Once()
		m.On("Get", mock.Anything, int64(7)).Return(c, nil).Once()
		msg := strings.Repeat("x", maxRequestBytes+1)
		mentions := mocks.NewMockChatMentions(t)
		h.mentions, h.applicationCtx = mentions, t.Context()
		mentions.EXPECT().Compose(t.Context(), msg).Return(msg, nil).Once()
		m.On("Send", mock.Anything, c, dto.ChatInput{Message: msg}, msg).Return(nil).Once()
		w := request(h.Send, "POST", `{"message":"`+msg+`"}`)
		require.Equal(t, 202, w.Code)
	})
	for _, tt := range []struct {
		err  error
		code int
	}{
		{apperrors.New(apperrors.Invalid, "invalid"), 400}, {apperrors.New(apperrors.NotFound, "missing"), 404}, {apperrors.New(apperrors.Conflict, "busy"), 409}, {apperrors.New(apperrors.Unavailable, "offline"), 503}, {errors.New("storage"), 500},
	} {
		w := httptest.NewRecorder()
		writeError(w, tt.err)
		require.Equal(t, tt.code, w.Code)
	}
}
