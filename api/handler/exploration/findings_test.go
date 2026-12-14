package exploration

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestFindingHTTPListShapeAndPatchPresence(t *testing.T) {
	queries := mockcomponent.NewMockExploration(t)
	h := &Handler{queries: queries}
	r := httptest.NewRequest("GET", "/?page=0&limit=999&severity=all&q=hello", nil)
	queries.EXPECT().Findings(r.Context(), dto.FindingQuery{Page: 0, Limit: 999, Paged: true, Filter: dto.FindingFilter{Severity: "all", Query: "hello"}}).Return(dto.FindingPage{Items: []dto.Finding{}, Page: 1, PageSize: 200, Paged: true}, nil).Once()
	w := httptest.NewRecorder()
	h.Findings(w, r)
	require.JSONEq(t, `{"items":[],"total":0,"page":1,"page_size":200}`, w.Body.String())
	r = httptest.NewRequest("PATCH", "/", strings.NewReader(`{"name":"","severity":null}`))
	r.SetPathValue("id", "8")
	name := ""
	queries.EXPECT().PatchFinding(r.Context(), int64(8), dto.FindingPatch{Name: &name}).Return(dto.Finding{ID: "8"}, nil).Once()
	w = httptest.NewRecorder()
	h.PatchFinding(w, r)
	require.Equal(t, 200, w.Code)
	r = httptest.NewRequest("PATCH", "/", strings.NewReader("bad json"))
	r.SetPathValue("id", "bad")
	w = httptest.NewRecorder()
	h.PatchFinding(w, r)
	require.Equal(t, 400, w.Code)
	require.JSONEq(t, `{"error":"bad finding id"}`, w.Body.String())
}

func TestFindingTrafficPermissionPrecedesBodyAndBindingPrecedesOffset(t *testing.T) {
	queries := mockcomponent.NewMockExploration(t)
	h := &Handler{queries: queries}
	r := httptest.NewRequest("POST", "/?context_task=1", strings.NewReader("invalid"))
	r.SetPathValue("id", "8")
	queries.EXPECT().FindingTrafficAccess(r.Context(), int64(8), "1", true).Return(apperrors.New(apperrors.Forbidden, "继承漏洞只读，请在来源任务中修改")).Once()
	w := httptest.NewRecorder()
	h.BindFindingTraffic(w, r)
	require.Equal(t, 403, w.Code)
	r = httptest.NewRequest("GET", "/?offset=bad", nil)
	r.SetPathValue("id", "8")
	r.SetPathValue("binding_id", "9")
	queries.EXPECT().FindingTrafficAccess(r.Context(), int64(8), "", false).Return(nil).Once()
	queries.EXPECT().FindingTrafficBinding(r.Context(), int64(8), int64(9)).Return(dto.FindingTrafficBinding{}, apperrors.New(apperrors.NotFound, "流量证据不存在")).Once()
	w = httptest.NewRecorder()
	h.FindingTrafficBody(w, r)
	require.Equal(t, 404, w.Code)
}

func TestFindingTrafficReorderPreservesEmptyArray(t *testing.T) {
	queries := mockcomponent.NewMockExploration(t)
	h := &Handler{queries: queries}
	r := httptest.NewRequest("PUT", "/", strings.NewReader(`{"version":4,"binding_ids":[]}`))
	r.SetPathValue("id", "8")
	write := queries.EXPECT().FindingTrafficAccess(r.Context(), int64(8), "", true).Return(nil).Once()
	edit := queries.EXPECT().EditFindingTraffic(r.Context(), dto.FindingTrafficEdit{FindingID: 8, Version: 4, Order: []int64{}}).Return(nil).Once()
	edit.NotBefore(write)
	read := queries.EXPECT().FindingTrafficAccess(r.Context(), int64(8), "", false).Return(nil).Once()
	read.NotBefore(edit)
	queries.EXPECT().FindingTraffic(r.Context(), int64(8)).Return(dto.FindingTraffic{FindingID: 8, Version: 5, Bindings: []dto.FindingTrafficBinding{}}, nil).Once()
	w := httptest.NewRecorder()
	h.EditFindingTraffic(w, r)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"finding_id":"8","version":5,"report_version":0,"bindings":[]}`, w.Body.String())
}

func TestFindingZIPRangeAndRelease(t *testing.T) {
	queries := mockcomponent.NewMockExploration(t)
	h := &Handler{queries: queries}
	reader := bytes.NewReader([]byte("abcdef"))
	r := httptest.NewRequest("GET", "/?scope=selected&format=md-zip&ids=1,%202", nil)
	r.Header.Set("Range", "bytes=2-4")
	queries.EXPECT().ExportFindings(r.Context(), dto.FindingExportQuery{Scope: "selected", Format: "md-zip", IDs: []int64{1, 2}}).Return(dto.FindingDownload{ID: 3, Filename: "findings.zip", ContentType: "application/zip", Modified: time.Unix(1000, 0), Size: 6, Range: true}, nil).Once()
	queries.EXPECT().SeekFindingDownload(r.Context(), uint64(3), mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, _ uint64, offset int64, whence int) (int64, error) {
		return reader.Seek(offset, whence)
	})
	queries.EXPECT().ReadFindingDownload(r.Context(), uint64(3), mock.Anything).RunAndReturn(func(_ context.Context, _ uint64, size int) ([]byte, error) {
		b := make([]byte, size)
		n, err := reader.Read(b)
		return b[:n], err
	})
	queries.EXPECT().CloseFindingDownload(uint64(3)).Once()
	w := httptest.NewRecorder()
	h.ExportFindings(w, r)
	require.Equal(t, http.StatusPartialContent, w.Code)
	require.Equal(t, "cde", w.Body.String())
	require.Equal(t, "bytes 2-4/6", w.Header().Get("Content-Range"))
	require.Equal(t, `attachment; filename="findings.zip"`, w.Header().Get("Content-Disposition"))
}

func TestFindingRetestsChecksAvailabilityBeforeID(t *testing.T) {
	queries := mockcomponent.NewMockExploration(t)
	h := &Handler{queries: queries}
	r := httptest.NewRequest("GET", "/", nil)
	r.SetPathValue("id", "bad")
	queries.EXPECT().FindingsReady(r.Context()).Return(apperrors.New(apperrors.Unavailable, "database unavailable")).Once()
	w := httptest.NewRecorder()
	h.FindingRetests(w, r)
	require.Equal(t, 503, w.Code)
}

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
