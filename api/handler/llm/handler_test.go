package llm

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
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func request(t *testing.T, f http.HandlerFunc, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	f(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestProfileRequestAndResponseContracts(t *testing.T) {
	for _, field := range []string{"", `,"streaming":false`, `,"streaming":true`, `,"streaming":null`} {
		t.Run(field, func(t *testing.T) {
			c := mockcomponent.NewMockLLM(t)
			c.On("Ready", mock.Anything).Return(nil)
			c.On("SaveProfile", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
				in := args.Get(1).(dto.LLMProfileInput)
				require.EqualValues(t, 42, in.ID)
				require.Equal(t, "secret", in.APIKey)
				if strings.Contains(field, "false") {
					require.NotNil(t, in.Streaming)
					require.False(t, *in.Streaming)
				} else if strings.Contains(field, "true") {
					require.NotNil(t, in.Streaming)
					require.True(t, *in.Streaming)
				} else {
					require.Nil(t, in.Streaming)
				}
			}).Return(int64(42), nil).Once()
			h := &Handler{llm: c}
			w := request(t, h.SaveProfile, "POST", "/api/llm/profiles", `{"id":42,"api_key":"secret"`+field+`}`)
			require.Equal(t, 200, w.Code)
			require.JSONEq(t, `{"id":42}`, w.Body.String())
		})
	}
	c := mockcomponent.NewMockLLM(t)
	c.On("Profiles", mock.Anything).Return([]dto.LLMProfile{{ID: "42", APIKeyHint: "…cret", Streaming: false}}, nil)
	w := request(t, (&Handler{llm: c}).Profiles, "GET", "/api/llm/profiles", "")
	require.Contains(t, w.Body.String(), `"id":"42"`)
	require.Contains(t, w.Body.String(), `"streaming":false`)
	require.NotContains(t, w.Body.String(), `"api_key":`)
}

func TestDecodeErrorsAndReadinessPrecedence(t *testing.T) {
	c := mockcomponent.NewMockLLM(t)
	h := &Handler{llm: c}
	for _, f := range []http.HandlerFunc{h.Configure, h.Test, h.Models} {
		w := request(t, f, "POST", "/api/llm", "{")
		require.Equal(t, 400, w.Code)
	}
	c.On("Ready", mock.Anything).Return(apperrors.New(apperrors.Unavailable, "offline"))
	for _, f := range []http.HandlerFunc{h.SaveProfile, h.ActivateProfile, h.SaveRetryPolicy, h.ResetPool} {
		w := request(t, f, "POST", "/api/llm", "{")
		require.Equal(t, 503, w.Code)
		require.JSONEq(t, `{"error":"offline"}`, w.Body.String())
	}
}

func TestRecordParsingAndEmptyJSON(t *testing.T) {
	c := mockcomponent.NewMockLLM(t)
	h := &Handler{llm: c}
	c.On("Records", mock.Anything, dto.LLMRecordFilter{Model: "m", Session: "s", Task: " 7 ", Page: 0, Size: 50}).Return(dto.LLMRecordPage{Records: []dto.LLMRecord{}}, nil)
	w := request(t, h.Records, "GET", "/api/llm/records?model=m&session=s&task=+7+&page=bad&size=bad", "")
	require.JSONEq(t, `{"records":[],"total":0}`, w.Body.String())
	c.On("RecordTasks", mock.Anything).Return([]dto.LLMTask(nil), nil)
	w = request(t, h.RecordTasks, "GET", "/api/llm/records/tasks", "")
	require.JSONEq(t, `{"tasks":null}`, w.Body.String())
	c.On("TokenByModel", mock.Anything, "7").Return([]dto.ModelTokenStat{}, nil)
	w = request(t, h.TokenByModel, "GET", "/api/llm/records/by-model?task=7", "")
	require.JSONEq(t, `{"models":[]}`, w.Body.String())
	w = request(t, h.Record, "GET", "/api/llm/records/invalid", "")
	require.Equal(t, 400, w.Code)
	require.JSONEq(t, `{"error":"invalid id"}`, w.Body.String())
}

func TestErrorStatusAndProbeFailure(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{apperrors.New(apperrors.Invalid, "bad"), 400},
		{apperrors.New(apperrors.NotFound, "gone"), 404},
		{apperrors.New(apperrors.Conflict, "busy"), 409},
		{apperrors.New(apperrors.Unavailable, "offline"), 503},
		{errors.New("failed"), 500},
	} {
		c := mockcomponent.NewMockLLM(t)
		c.On("DeleteRecords", mock.Anything, "7").Return(int64(0), tc.err)
		w := request(t, (&Handler{llm: c}).DeleteRecords, "DELETE", "/api/llm/records?task=7", "")
		require.Equal(t, tc.status, w.Code)
	}
	c := mockcomponent.NewMockLLM(t)
	c.On("Test", mock.Anything, dto.LLMTestInput{}).Return(dto.LLMTestResult{Error: "unreachable"}, nil)
	w := request(t, (&Handler{llm: c}).Test, "POST", "/api/llm/test", "{}")
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"ok":false,"error":"unreachable"}`, w.Body.String())
}

func TestRequestContextAndPathID(t *testing.T) {
	c := mockcomponent.NewMockLLM(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c.On("Record", mock.MatchedBy(func(ctx context.Context) bool { return ctx.Err() == context.Canceled }), int64(9007199254740993)).Return(&dto.LLMRecord{ID: 9007199254740993}, nil)
	r := httptest.NewRequest("GET", "/api/llm/records/9007199254740993", nil).WithContext(ctx)
	r.SetPathValue("id", "9007199254740993")
	w := httptest.NewRecorder()
	(&Handler{llm: c}).Record(w, r)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"id":9007199254740993`)
}
