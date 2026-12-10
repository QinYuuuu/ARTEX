package exploration

import (
	"encoding/json"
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

func TestDeepenFindingRequestValidation(t *testing.T) {
	queries := mockcomponent.NewMockExploration(t)
	h := &Handler{queries: queries}

	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"description":"dig"}`))
	r.SetPathValue("id", "bad")
	w := httptest.NewRecorder()
	h.DeepenFinding(w, r)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.JSONEq(t, `{"error":"bad finding id"}`, w.Body.String())

	r = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{`))
	r.SetPathValue("id", "5")
	w = httptest.NewRecorder()
	h.DeepenFinding(w, r)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "bad json: ")

	oversized := `{"description":"` + strings.Repeat("x", (32<<10)+1) + `"}`
	r = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(oversized))
	r.SetPathValue("id", "5")
	w = httptest.NewRecorder()
	h.DeepenFinding(w, r)
	require.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
	require.JSONEq(t, `{"error":"请求正文过大"}`, w.Body.String())
}

func TestDeepenFindingResponseAndErrorMapping(t *testing.T) {
	queries := mockcomponent.NewMockExploration(t)
	h := &Handler{queries: queries}

	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"description":"  chain it  "}`))
	r.SetPathValue("id", "5")
	queries.EXPECT().DeepenFinding(mock.Anything, dto.FindingDeepen{FindingID: 5, Description: "  chain it  "}).
		Return(dto.FindingDeepenResult{TaskID: "7", IntentID: "9", State: "open", Queued: true}, nil).Once()
	w := httptest.NewRecorder()
	h.DeepenFinding(w, r)
	require.Equal(t, http.StatusOK, w.Code)
	require.JSONEq(t, `{"task_id":"7","intent_id":"9","state":"open","queued":true}`, w.Body.String())

	r = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"description":"dig"}`))
	r.SetPathValue("id", "5")
	queries.EXPECT().DeepenFinding(mock.Anything, dto.FindingDeepen{FindingID: 5, Description: "dig"}).
		Return(dto.FindingDeepenResult{}, apperrors.New(apperrors.Conflict, "task is being deleted")).Once()
	w = httptest.NewRecorder()
	h.DeepenFinding(w, r)
	require.Equal(t, http.StatusConflict, w.Code)
}

func TestStartFindingRetestChecksReadinessBeforeRequest(t *testing.T) {
	queries := mockcomponent.NewMockExploration(t)
	h := &Handler{queries: queries}
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{`))
	r.SetPathValue("id", "bad")
	queries.EXPECT().FindingsReady(mock.Anything).
		Return(apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")).Once()
	w := httptest.NewRecorder()
	h.StartFindingRetest(w, r)
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.JSONEq(t, `{"error":"管理后台数据源(PostgreSQL)未连接"}`, w.Body.String())
}

func TestStartFindingRetestRequestAndCreatedStatus(t *testing.T) {
	queries := mockcomponent.NewMockExploration(t)
	h := &Handler{queries: queries}

	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{}`))
	r.SetPathValue("id", "bad")
	queries.EXPECT().FindingsReady(mock.Anything).Return(nil).Once()
	w := httptest.NewRecorder()
	h.StartFindingRetest(w, r)
	require.Equal(t, http.StatusBadRequest, w.Code)

	r = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"notes":"only the API"}`))
	r.SetPathValue("id", "5")
	queries.EXPECT().FindingsReady(mock.Anything).Return(nil).Once()
	queries.EXPECT().StartFindingRetest(mock.Anything, dto.FindingRetestStart{FindingID: 5, Notes: "only the API"}).
		Return(dto.FindingRetestStartResult{Retest: dto.FindingRetest{ID: 4, FindingID: 5, Status: "pending"}, Created: true}, nil).Once()
	w = httptest.NewRecorder()
	h.StartFindingRetest(w, r)
	require.Equal(t, http.StatusAccepted, w.Code)
	var body struct {
		Retest  dto.FindingRetest `json:"retest"`
		Created bool              `json:"created"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.True(t, body.Created)
	require.Equal(t, int64(4), body.Retest.ID)
	require.Equal(t, "pending", body.Retest.Status)

	r = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{}`))
	r.SetPathValue("id", "5")
	queries.EXPECT().FindingsReady(mock.Anything).Return(nil).Once()
	queries.EXPECT().StartFindingRetest(mock.Anything, dto.FindingRetestStart{FindingID: 5}).
		Return(dto.FindingRetestStartResult{Retest: dto.FindingRetest{ID: 4, FindingID: 5}}, nil).Once()
	w = httptest.NewRecorder()
	h.StartFindingRetest(w, r)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.False(t, body.Created)
}
