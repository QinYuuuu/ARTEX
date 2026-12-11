package tasks

import (
	"net/http/httptest"
	"strings"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestCoverageProtocol(t *testing.T) {
	c := mockcomponent.NewMockTasks(t)
	h := &Handler{tasks: c}
	c.EXPECT().Coverage(mock.Anything, "7").Return(dto.TaskCoverage{}, apperrors.New(apperrors.Unavailable, "asset store 未启用")).Once()
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/tasks/7/coverage", nil)
	r.SetPathValue("id", "7")
	h.Coverage(w, r)
	require.Equal(t, 503, w.Code)

	c.EXPECT().Coverage(mock.Anything, "7").Return(dto.TaskCoverage{Enabled: false, ByType: []dto.CoverageByType{}}, nil).Once()
	w = httptest.NewRecorder()
	h.Coverage(w, r)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"enabled":false,"scope_rows":0,"denominator":0,"tested":0,"pct":null,"by_type":[]}`, w.Body.String())
}

func TestAssetRefsPrecedence(t *testing.T) {
	c := mockcomponent.NewMockTasks(t)
	h := &Handler{tasks: c}
	c.EXPECT().CheckExists(mock.Anything, "7").Return(apperrors.New(apperrors.NotFound, "task not found")).Once()
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/tasks/7/asset-refs", nil)
	r.SetPathValue("id", "7")
	h.AssetRefs(w, r)
	require.Equal(t, 404, w.Code)

	c.EXPECT().CheckExists(mock.Anything, "7").Return(nil).Once()
	w = httptest.NewRecorder()
	h.AssetRefs(w, r)
	require.Equal(t, 400, w.Code)
	require.JSONEq(t, `{"error":"需要 asset_id"}`, w.Body.String())

	c.EXPECT().CheckExists(mock.Anything, "7").Return(nil).Once()
	c.EXPECT().AssetRefs(mock.Anything, "7", int64(9)).Return(dto.TaskAssetRefs{
		Intents: []dto.TaskAssetRef{}, Facts: []dto.TaskAssetRef{{ID: 1, Kind: "fact"}}, Findings: []dto.TaskAssetRef{},
	}, nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("GET", "/api/tasks/7/asset-refs?asset_id=9", nil)
	r.SetPathValue("id", "7")
	h.AssetRefs(w, r)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"intents":[],"facts":[{"id":1,"kind":"fact","state":"","summary":""}],"findings":[]}`, w.Body.String())
}

func TestAttachAssetsProtocol(t *testing.T) {
	c := mockcomponent.NewMockTasks(t)
	h := &Handler{tasks: c}
	c.EXPECT().CheckExists(mock.Anything, "7").Return(nil).Once()
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/api/tasks/7/assets", strings.NewReader(`{"asset_ids":[1],"source_summary":"`+strings.Repeat("a", maxTaskAssetRequestBytes)+`"}`))
	r.SetPathValue("id", "7")
	h.AttachAssets(w, r)
	require.Equal(t, 413, w.Code)

	c.EXPECT().CheckExists(mock.Anything, "7").Return(nil).Once()
	c.EXPECT().AttachAssets(mock.Anything, "7", mock.Anything).Return(dto.TaskAssetAttachResult{Scope: &dto.TaskAssetScopeMutation{Requested: 1, ScopesAdded: 1}}, nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("POST", "/api/tasks/7/assets", strings.NewReader(`{"scope":["x"]}`))
	r.SetPathValue("id", "7")
	h.AttachAssets(w, r)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"requested":1,"assets_linked":0,"assets_existing":0,"scopes_added":1,"scopes_existing":0}`, w.Body.String())

	c.EXPECT().CheckExists(mock.Anything, "7").Return(nil).Once()
	c.EXPECT().AttachAssets(mock.Anything, "7", mock.Anything).Return(dto.TaskAssetAttachResult{Mutation: &dto.TaskAssetMutation{Requested: 1, Attached: 1}}, nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("POST", "/api/tasks/7/assets", strings.NewReader(`{"asset_ids":[1]}`))
	r.SetPathValue("id", "7")
	h.AttachAssets(w, r)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"requested":1,"attached":1,"existing":0}`, w.Body.String())
}

func TestDetachAndScopeProtocol(t *testing.T) {
	c := mockcomponent.NewMockTasks(t)
	h := &Handler{tasks: c}
	c.EXPECT().CheckExists(mock.Anything, "7").Return(nil).Once()
	w := httptest.NewRecorder()
	r := httptest.NewRequest("DELETE", "/api/tasks/7/assets/x", nil)
	r.SetPathValue("id", "7")
	r.SetPathValue("assetID", "x")
	h.DetachAsset(w, r)
	require.Equal(t, 400, w.Code)
	require.JSONEq(t, `{"error":"bad asset id"}`, w.Body.String())

	c.EXPECT().CheckExists(mock.Anything, "7").Return(nil).Once()
	c.EXPECT().DetachAsset(mock.Anything, "7", int64(9)).Return(int64(9), nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("DELETE", "/api/tasks/7/assets/9", nil)
	r.SetPathValue("id", "7")
	r.SetPathValue("assetID", "9")
	h.DetachAsset(w, r)
	require.JSONEq(t, `{"detached":9}`, w.Body.String())

	c.EXPECT().ListScope(mock.Anything, "7").Return(nil, nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("GET", "/api/tasks/7/scope", nil)
	r.SetPathValue("id", "7")
	h.ListScope(w, r)
	require.JSONEq(t, `{"scope":null}`, w.Body.String())

	c.EXPECT().PrepareAssets(mock.Anything, "7").Return(nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("POST", "/api/tasks/7/scope", strings.NewReader("{"))
	r.SetPathValue("id", "7")
	h.AddScope(w, r)
	require.Equal(t, 400, w.Code)
	require.JSONEq(t, `{"error":"invalid JSON"}`, w.Body.String())

	c.EXPECT().PrepareAssets(mock.Anything, "7").Return(nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("DELETE", "/api/tasks/7/scope/x", nil)
	r.SetPathValue("id", "7")
	r.SetPathValue("sid", "x")
	h.DeleteScope(w, r)
	require.Equal(t, 400, w.Code)
	require.JSONEq(t, `{"error":"invalid scope id"}`, w.Body.String())

	c.EXPECT().PrepareAssets(mock.Anything, "7").Return(nil).Once()
	c.EXPECT().DeleteScope(mock.Anything, "7", int64(3)).Return(nil).Once()
	w = httptest.NewRecorder()
	r = httptest.NewRequest("DELETE", "/api/tasks/7/scope/3", nil)
	r.SetPathValue("id", "7")
	r.SetPathValue("sid", "3")
	h.DeleteScope(w, r)
	require.JSONEq(t, `{"ok":true}`, w.Body.String())
}
