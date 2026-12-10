package assetsync

import (
	"encoding/json"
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

func TestConfigurePreservesPermissiveJSON(t *testing.T) {
	for _, tc := range []struct {
		body  string
		input dto.AssetSyncDatasource
	}{
		{"", dto.AssetSyncDatasource{}}, {"{", dto.AssetSyncDatasource{}}, {"null", dto.AssetSyncDatasource{}},
		{`{"url":" local ","api_key":" key "}`, dto.AssetSyncDatasource{URL: " local ", APIKey: " key "}},
		{`{"url":"local","api_key":7}`, dto.AssetSyncDatasource{URL: "local"}},
	} {
		t.Run(tc.body, func(t *testing.T) {
			c := mocks.NewMockAssetSync(t)
			c.EXPECT().Ready(mock.Anything).Return(nil).Once()
			c.EXPECT().Configure(mock.Anything, tc.input).Return(dto.AssetSyncDatasourceResult{ID: 7}, nil).Once()
			w := httptest.NewRecorder()
			(&Handler{sync: c}).Configure(w, httptest.NewRequest("POST", "/", strings.NewReader(tc.body)))
			require.Equal(t, 200, w.Code)
			require.JSONEq(t, `{"id":7,"enabled":false}`, w.Body.String())
		})
	}
}
func TestRunDecodingAndUnavailablePrecedence(t *testing.T) {
	for _, offline := range []bool{false, true} {
		for _, configure := range []bool{false, true} {
			c := mocks.NewMockAssetSync(t)
			h := &Handler{sync: c}
			var err error
			if offline {
				err = apperrors.New(apperrors.Unavailable, "database unavailable")
			}
			c.EXPECT().Ready(mock.Anything).Return(err).Once()
			if configure && !offline {
				c.EXPECT().Configure(mock.Anything, dto.AssetSyncDatasource{}).Return(dto.AssetSyncDatasourceResult{}, nil).Once()
			}
			w := httptest.NewRecorder()
			r := httptest.NewRequest("POST", "/", strings.NewReader(`{`))
			if configure {
				h.Configure(w, r)
			} else {
				h.Run(w, r)
			}
			status := 400
			if configure {
				status = 200
			}
			if offline {
				status = 503
			}
			require.Equal(t, status, w.Code)
			if !configure && !offline {
				require.Contains(t, w.Body.String(), "invalid JSON: ")
			}
		}
	}
	c := mocks.NewMockAssetSync(t)
	c.EXPECT().Ready(mock.Anything).Return(nil).Once()
	input := dto.AssetSyncInput{Dimension: "task", Targets: []string{"task"}, AssetTypes: []string{"app"}, PageSize: 20}
	c.EXPECT().Run(mock.Anything, input).Return(dto.AssetSyncResult{Synced: map[string]int{"app": 1}}, nil).Once()
	w := httptest.NewRecorder()
	(&Handler{sync: c}).Run(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"dimension":"task","targets":["task"],"asset_types":["app"],"page_size":20}`)))
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"synced":{"app":1},"companies":null,"warnings":null,"errors":null}`, w.Body.String())
}
func TestListQueryDefaultsAndRawShapes(t *testing.T) {
	for _, tc := range []struct {
		url   string
		query dto.AssetSyncQuery
	}{
		{"/", dto.AssetSyncQuery{Page: 1, Size: 50}},
		{"/?page=bad&size=-2", dto.AssetSyncQuery{Page: 1, Size: 50}},
		{"/?page=0&size=999999999999999999999999", dto.AssetSyncQuery{Page: 1, Size: 50}},
		{"/?page=2&size=1000&search=%20name%20", dto.AssetSyncQuery{Page: 2, Size: 1000, Search: " name "}},
	} {
		c := mocks.NewMockAssetSync(t)
		h := &Handler{sync: c}
		c.EXPECT().Projects(mock.Anything, tc.query).Return(dto.AssetSyncProjects{Projects: json.RawMessage(`null`)}, nil).Once()
		w := httptest.NewRecorder()
		h.Projects(w, httptest.NewRequest("GET", tc.url, nil))
		require.Equal(t, 200, w.Code)
		require.JSONEq(t, `{"projects":null,"tag":null}`, w.Body.String())
		c.EXPECT().Tasks(mock.Anything, tc.query).Return(dto.AssetSyncTasks{Tasks: json.RawMessage(`[]`)}, nil).Once()
		w = httptest.NewRecorder()
		h.Tasks(w, httptest.NewRequest("GET", tc.url, nil))
		require.JSONEq(t, `{"tasks":[]}`, w.Body.String())
	}
}
func TestStatusAndErrors(t *testing.T) {
	c := mocks.NewMockAssetSync(t)
	h := &Handler{sync: c}
	c.EXPECT().Status(mock.Anything).Return(dto.AssetSyncStatus{Tools: []string{}}, nil).Once()
	w := httptest.NewRecorder()
	h.Status(w, httptest.NewRequest(http.MethodGet, "/", nil))
	require.JSONEq(t, `{"exists":false,"configured":false,"enabled":false,"reachable":false,"tools":[]}`, w.Body.String())
	for _, tc := range []struct {
		err  error
		code int
	}{
		{apperrors.New(apperrors.Invalid, "invalid"), 400}, {apperrors.New(apperrors.Upstream, "upstream"), 502},
		{apperrors.New(apperrors.Unavailable, "offline"), 503}, {errors.New("storage"), 500},
	} {
		c.EXPECT().Status(mock.Anything).Return(dto.AssetSyncStatus{}, tc.err).Once()
		w = httptest.NewRecorder()
		h.Status(w, httptest.NewRequest("GET", "/", nil))
		require.Equal(t, tc.code, w.Code)
		var out map[string]string
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		require.Equal(t, tc.err.Error(), out["error"])
	}
}
