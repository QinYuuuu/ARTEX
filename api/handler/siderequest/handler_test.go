package siderequest

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func conversationRequest(method, body string) *http.Request {
	r := httptest.NewRequest(method, "/?before=17", strings.NewReader(body))
	r.SetPathValue("id", "1")
	return r
}

var conversationRef = dto.SideRequestParentRef{Kind: "conversation", ID: 1, TaskKey: "1"}

func TestNewPropagatesComponentInitializationError(t *testing.T) {
	for _, cfg := range []*config.Config{nil, {}, {RuntimeID: "uninitialized-handler-test"}} {
		h, err := New(cfg)
		require.Nil(t, h)
		require.ErrorContains(t, err, "create side request component")
	}
}

func TestHistoryPreservesNullAndEmptyArray(t *testing.T) {
	for _, items := range [][]dto.SideRequest{nil, {}} {
		service := mockcomponent.NewMockSideRequest(t)
		prepared := dto.SideRequestContext{Parent: dto.SideQuestionParent{ConversationID: 1}}
		service.EXPECT().Prepare(mock.Anything, conversationRef, true).Return(prepared, nil).Once()
		service.EXPECT().History(mock.Anything, prepared, int64(17)).Return(dto.SideRequestHistory{Items: items}, nil).Once()
		h := &Handler{requests: service}
		w := httptest.NewRecorder()
		h.Conversation(w, conversationRequest("GET", ""))
		require.Equal(t, 200, w.Code)
		require.Equal(t, "application/json", w.Header().Get("Content-Type"))
		wantItems := "null"
		if items != nil {
			wantItems = "[]"
		}
		require.JSONEq(t, `{"items":`+wantItems+`,"current":null,"next_cursor":0,"snapshot":null}`, w.Body.String())
	}
}

func TestSubmitResponseAndRawInput(t *testing.T) {
	for _, reused := range []bool{false, true} {
		service := mockcomponent.NewMockSideRequest(t)
		prepared := dto.SideRequestContext{}
		service.EXPECT().Prepare(mock.Anything, conversationRef, true).Return(prepared, nil).Once()
		r := conversationRequest("POST", `{"question":" hello ","client_request_id":"one"}`)
		mentions := mockcomponent.NewMockChatMentions(t)
		if !reused {
			mentions.EXPECT().Compose(r.Context(), "hello").Return("expanded", nil).Once()
		}
		// Trimming and business validation belong to the component.
		service.EXPECT().Submit(r.Context(), prepared, dto.SideRequestInput{Question: " hello ", ClientID: "one"}, mock.Anything).
			RunAndReturn(func(_ context.Context, _ dto.SideRequestContext, _ dto.SideRequestInput, expand func(string) (string, error)) (dto.SideRequestSubmission, error) {
				if !reused {
					got, err := expand("hello")
					require.NoError(t, err)
					require.Equal(t, "expanded", got)
				}
				return dto.SideRequestSubmission{Request: &dto.SideRequest{ID: "request-1", Status: "running"}, Reused: reused}, nil
			}).Once()
		w := httptest.NewRecorder()
		(&Handler{requests: service, mentions: mentions}).Conversation(w, r)
		want := 202
		if reused {
			want = 200
		}
		require.Equal(t, want, w.Code)
		require.Contains(t, w.Body.String(), `"id":"request-1"`)
		require.NotContains(t, w.Body.String(), "Reused")
	}
}

func TestSubmitReturnsReferenceError(t *testing.T) {
	service := mockcomponent.NewMockSideRequest(t)
	mentions := mockcomponent.NewMockChatMentions(t)
	r := conversationRequest("POST", `{"question":"@[资产#42]","client_request_id":"one"}`)
	prepared := dto.SideRequestContext{}
	service.EXPECT().Prepare(r.Context(), conversationRef, true).Return(prepared, nil).Once()
	mentions.EXPECT().Compose(r.Context(), "@[资产#42]").Return("", apperrors.New(apperrors.Invalid, "引用不存在")).Once()
	service.EXPECT().Submit(r.Context(), prepared, mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, _ dto.SideRequestContext, in dto.SideRequestInput, expand func(string) (string, error)) (dto.SideRequestSubmission, error) {
			_, err := expand(in.Question)
			return dto.SideRequestSubmission{}, err
		}).Once()
	w := httptest.NewRecorder()
	(&Handler{requests: service, mentions: mentions}).Conversation(w, r)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.JSONEq(t, `{"error":"引用不存在"}`, w.Body.String())
}

func TestBadBodyAndSizeLimit(t *testing.T) {
	for _, body := range []string{"{", `{"question":"` + strings.Repeat("x", 32<<10) + `"}`} {
		service := mockcomponent.NewMockSideRequest(t)
		service.EXPECT().Prepare(mock.Anything, conversationRef, true).Return(dto.SideRequestContext{}, nil).Once()
		w := httptest.NewRecorder()
		(&Handler{requests: service}).Conversation(w, conversationRequest("POST", body))
		require.Equal(t, 400, w.Code)
		require.JSONEq(t, `{"error":"bad json"}`, w.Body.String())
	}
}

func TestPreparationErrorsPrecedeBodyDecoding(t *testing.T) {
	service := mockcomponent.NewMockSideRequest(t)
	service.EXPECT().Prepare(mock.Anything, conversationRef, true).Return(dto.SideRequestContext{}, apperrors.New(apperrors.Unavailable, "旁路服务不可用")).Once()
	w := httptest.NewRecorder()
	(&Handler{requests: service}).Conversation(w, conversationRequest("POST", "{"))
	require.Equal(t, 503, w.Code)
	require.JSONEq(t, `{"error":"旁路服务不可用"}`, w.Body.String())
}

func TestClearDoesNotLoadSnapshot(t *testing.T) {
	service := mockcomponent.NewMockSideRequest(t)
	prepared := dto.SideRequestContext{Parent: dto.SideQuestionParent{ConversationID: 1}}
	service.EXPECT().Prepare(mock.Anything, conversationRef, false).Return(prepared, nil).Once()
	service.EXPECT().Clear(mock.Anything, prepared.Parent).Return(nil).Once()
	w := httptest.NewRecorder()
	(&Handler{requests: service}).Conversation(w, conversationRequest("DELETE", ""))
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"cleared":true}`, w.Body.String())
}

func TestErrorMapping(t *testing.T) {
	for _, tt := range []struct {
		err    error
		status int
	}{
		{apperrors.New(apperrors.Invalid, "invalid"), 400},
		{apperrors.New(apperrors.NotFound, "missing"), 404},
		{apperrors.New(apperrors.Conflict, "conflict"), 409},
		{apperrors.New(apperrors.Unavailable, "unavailable"), 503},
		{apperrors.New(apperrors.RateLimited, "busy"), 429},
		{errors.New("store failed"), 500},
	} {
		t.Run(tt.err.Error(), func(t *testing.T) {
			service := mockcomponent.NewMockSideRequest(t)
			service.EXPECT().Cancel(mock.Anything, "request-1").Return(tt.err).Once()
			r := httptest.NewRequest("POST", "/", nil)
			r.SetPathValue("requestID", "request-1")
			w := httptest.NewRecorder()
			(&Handler{requests: service}).Cancel(w, r)
			require.Equal(t, tt.status, w.Code)
			require.JSONEq(t, `{"error":"`+tt.err.Error()+`"}`, w.Body.String())
		})
	}
}

func TestPathParsingPreservesTaskKey(t *testing.T) {
	for _, tt := range []struct {
		id, iid string
		parsed  dto.SideRequestParentRef
	}{
		{"001", "2", dto.SideRequestParentRef{Kind: "worker", ID: 1, TaskKey: "001", IntentID: 2}},
		{"bad", "999999999999999999999999", dto.SideRequestParentRef{Kind: "worker", TaskKey: "bad"}},
	} {
		service := mockcomponent.NewMockSideRequest(t)
		service.EXPECT().Prepare(mock.Anything, tt.parsed, true).Return(dto.SideRequestContext{}, apperrors.New(apperrors.Invalid, "bad id")).Once()
		r := httptest.NewRequest("GET", "/", nil)
		r.SetPathValue("id", tt.id)
		r.SetPathValue("iid", tt.iid)
		(&Handler{requests: service}).Worker(httptest.NewRecorder(), r)
	}
}

func eventRequest() *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	r.SetPathValue("requestID", "request-1")
	return r
}

func TestEventsSequenceAndClear(t *testing.T) {
	service := mockcomponent.NewMockSideRequest(t)
	first := &dto.SideRequest{ID: "request-1", Status: "running", Sequence: 2}
	service.EXPECT().Request(mock.Anything, "request-1").Return(first, nil).Twice()
	service.EXPECT().Request(mock.Anything, "request-1").Return(nil, nil).Once()
	w := httptest.NewRecorder()
	(&Handler{requests: service, applicationCtx: context.Background()}).Events(w, eventRequest())
	require.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))
	require.Equal(t, "no-cache", w.Header().Get("Cache-Control"))
	require.Equal(t, "no", w.Header().Get("X-Accel-Buffering"))
	require.Equal(t, 1, strings.Count(w.Body.String(), "event: snapshot"))
	require.Contains(t, w.Body.String(), "id: 2\nevent: snapshot\ndata: ")
	require.True(t, strings.HasSuffix(w.Body.String(), "event: cleared\ndata: {}\n\n"))
	require.True(t, w.Flushed)
}

func TestEventsCompletedAndInitialErrors(t *testing.T) {
	for _, tt := range []struct {
		row    *dto.SideRequest
		err    error
		status int
	}{
		{&dto.SideRequest{Status: "completed", Sequence: 1}, nil, 200},
		{nil, nil, 404},
		{nil, errors.New("read failed"), 500},
	} {
		service := mockcomponent.NewMockSideRequest(t)
		service.EXPECT().Request(mock.Anything, "request-1").Return(tt.row, tt.err).Once()
		w := httptest.NewRecorder()
		(&Handler{requests: service, applicationCtx: context.Background()}).Events(w, eventRequest())
		require.Equal(t, tt.status, w.Code)
		if tt.status == 200 {
			require.Contains(t, w.Body.String(), "event: snapshot")
		} else {
			require.Equal(t, "application/json", w.Header().Get("Content-Type"))
			require.NotContains(t, w.Body.String(), "event:")
		}
	}
}

type flushCallback struct {
	*httptest.ResponseRecorder
	afterFlush func()
}

func (w *flushCallback) Flush() { w.ResponseRecorder.Flush(); w.afterFlush() }

func TestEventsStopsOnRequestOrApplicationCancellation(t *testing.T) {
	for _, application := range []bool{false, true} {
		service := mockcomponent.NewMockSideRequest(t)
		service.EXPECT().Request(mock.Anything, "request-1").Return(&dto.SideRequest{Status: "running"}, nil).Once()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r := eventRequest()
		appCtx := context.Background()
		if application {
			appCtx = ctx
		} else {
			r = r.WithContext(ctx)
		}
		w := &flushCallback{httptest.NewRecorder(), cancel}
		(&Handler{requests: service, applicationCtx: appCtx}).Events(w, r)
		require.Contains(t, w.Body.String(), "event: snapshot")
	}
}

func TestEventsRequiresFlusher(t *testing.T) {
	w := httptest.NewRecorder()
	// Hide the recorder's Flush method to exercise the non-streaming writer.
	(&Handler{}).Events(struct{ http.ResponseWriter }{w}, eventRequest())
	require.Equal(t, 500, w.Code)
	require.JSONEq(t, `{"error":"streaming unavailable"}`, w.Body.String())
}
