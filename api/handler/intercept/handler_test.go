package intercept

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

func TestHistoryQueryAndEnvelopes(t *testing.T) {
	for _, tc := range []struct {
		query string
		want  dto.InterceptQuery
	}{{"", dto.InterceptQuery{Page: 1, Size: 20}}, {"?page=bad&size=999&status=denied&decision_source=model", dto.InterceptQuery{Page: 1, Size: 999, Paginated: true, Filter: dto.InterceptApprovalFilter{Status: "denied", DecisionSource: "model"}}}} {
		c := mocks.NewMockIntercept(t)
		h := &Handler{intercept: c}
		c.EXPECT().History(mock.Anything, tc.want).Return(dto.InterceptPage{Items: []dto.InterceptApprovalRow{}}, nil).Once()
		w := httptest.NewRecorder()
		h.History(w, httptest.NewRequest("GET", "/"+tc.query, nil))
		require.Equal(t, 200, w.Code)
		require.JSONEq(t, `{"items":[],"total":0}`, w.Body.String())
	}
}
func TestReadinessPrecedesParsing(t *testing.T) {
	for _, readyErr := range []error{nil, apperrors.New(apperrors.Unavailable, "offline")} {
		c := mocks.NewMockIntercept(t)
		h := &Handler{intercept: c}
		c.EXPECT().Ready(mock.Anything).Return(readyErr).Once()
		r := httptest.NewRequest("PUT", "/", strings.NewReader("{"))
		r.SetPathValue("id", "invalid")
		w := httptest.NewRecorder()
		h.UpdateRule(w, r)
		if readyErr != nil {
			require.Equal(t, 503, w.Code)
			require.JSONEq(t, `{"error":"offline"}`, w.Body.String())
		} else {
			require.Equal(t, 400, w.Code)
			require.JSONEq(t, `{"error":"bad rule id"}`, w.Body.String())
		}
	}
}
func TestDecodeAndDecision(t *testing.T) {
	c := mocks.NewMockIntercept(t)
	h := &Handler{intercept: c}
	for _, body := range []string{"", "{"} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		r.SetPathValue("id", "7")
		w := httptest.NewRecorder()
		h.Decide(w, r)
		require.Equal(t, 400, w.Code)
	}
	c.EXPECT().Decide(mock.Anything, int64(7), "allowed").Return(nil).Once()
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"decision":"allowed"} {}`))
	r.SetPathValue("id", "7")
	w := httptest.NewRecorder()
	h.Decide(w, r)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"ok":true}`, w.Body.String())
}
func TestExecutionStatusAndPath(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{{apperrors.New(apperrors.NotFound, "missing"), 404}, {apperrors.New(apperrors.Gone, "deleted"), 410}, {apperrors.New(apperrors.Conflict, "unavailable"), 409}, {errors.New("db failed"), 500}} {
		c := mocks.NewMockIntercept(t)
		h := &Handler{intercept: c}
		c.EXPECT().Ready(mock.Anything).Return(nil).Once()
		c.EXPECT().Execution(mock.Anything, int64(7), int64(8)).Return(nil, tc.err).Once()
		r := httptest.NewRequest("GET", "/?conversation=8", nil)
		r.SetPathValue("id", "7")
		w := httptest.NewRecorder()
		h.Execution(w, r)
		require.Equal(t, tc.status, w.Code)
		require.Contains(t, w.Body.String(), tc.err.Error())
	}
	for _, id := range []string{"0", "-1", "bad"} {
		c := mocks.NewMockIntercept(t)
		h := &Handler{intercept: c}
		c.EXPECT().Ready(mock.Anything).Return(nil).Once()
		r := httptest.NewRequest("GET", "/", nil)
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		h.Detail(w, r)
		require.Equal(t, http.StatusBadRequest, w.Code)
	}
}
