package mcp

import (
	"encoding/json"
	"errors"
	"math"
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

func TestSaveProtocolAndAvailability(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		offline    bool
		status     int
	}{
		{"invalid", "{", false, 400}, {"empty", "", false, 400}, {"offline before decode", "{", true, 503},
		{"single JSON value", `{"name":"test","transport":"http","args":null,"env":{"Header":"value"},"enabled":true,"insecure":true} {}`, false, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := mocks.NewMockMCP(t)
			h := &Handler{mcp: c}
			var readyErr error
			if tc.offline {
				readyErr = apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
			}
			c.EXPECT().Ready(mock.Anything).Return(readyErr).Once()
			if tc.status == 200 {
				c.EXPECT().Save(mock.Anything, dto.MCPServer{Name: "test", Transport: "http", Args: json.RawMessage(`null`), Env: json.RawMessage(`{"Header":"value"}`), Enabled: true, Insecure: true}).Return(int64(7), nil).Once()
			}
			w := httptest.NewRecorder()
			h.Save(w, httptest.NewRequest("POST", "/api/mcp", strings.NewReader(tc.body)))
			require.Equal(t, tc.status, w.Code)
			if tc.status == 200 {
				require.JSONEq(t, `{"id":7}`, w.Body.String())
			}
			if tc.name == "empty" {
				require.JSONEq(t, `{"error":"EOF"}`, w.Body.String())
			}
		})
	}
}

func TestLegacyPathParsing(t *testing.T) {
	for _, tc := range []struct {
		path string
		id   int64
	}{{"bad", 0}, {"0", 0}, {"-7", -7}, {"7", 7}, {"999999999999999999999999", math.MaxInt64}} {
		c := mocks.NewMockMCP(t)
		h := &Handler{mcp: c}
		c.EXPECT().Delete(mock.Anything, tc.id).Return(nil).Once()
		r := httptest.NewRequest("DELETE", "/", nil)
		r.SetPathValue("id", tc.path)
		w := httptest.NewRecorder()
		h.Delete(w, r)
		require.Equal(t, 200, w.Code)
		var out map[string]int64
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		require.Equal(t, tc.id, out["deleted"])
	}
}

func TestResponseShapesAndDiscoveryErrors(t *testing.T) {
	c := mocks.NewMockMCP(t)
	h := &Handler{mcp: c}
	c.EXPECT().List(mock.Anything).Return([]dto.MCPServer{}, nil).Once()
	w := httptest.NewRecorder()
	h.List(w, httptest.NewRequest("GET", "/", nil))
	require.JSONEq(t, `{"servers":[]}`, w.Body.String())
	c.EXPECT().Tools(mock.Anything, int64(7)).Return([]dto.MCPTool{}, nil).Once()
	r := httptest.NewRequest("GET", "/", nil)
	r.SetPathValue("id", "7")
	w = httptest.NewRecorder()
	h.Tools(w, r)
	require.JSONEq(t, `{"tools":[]}`, w.Body.String())
	c.EXPECT().Refresh(mock.Anything, int64(7)).Return(nil, nil).Once()
	w = httptest.NewRecorder()
	h.Refresh(w, r)
	require.JSONEq(t, `{"tools":null}`, w.Body.String())
	for _, tc := range []struct {
		err    error
		status int
	}{
		{apperrors.New(apperrors.NotFound, "MCP 不存在"), 404},
		{apperrors.New(apperrors.Upstream, "工具发现失败：offline"), 502},
		{apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接"), 503},
		{errors.New("storage failure"), 500},
	} {
		c.EXPECT().Refresh(mock.Anything, int64(7)).Return(nil, tc.err).Once()
		w = httptest.NewRecorder()
		h.Refresh(w, r)
		require.Equal(t, tc.status, w.Code)
		var out map[string]string
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		require.Equal(t, tc.err.Error(), out["error"])
	}
}

func TestHandlersPropagateRequestContext(t *testing.T) {
	c := mocks.NewMockMCP(t)
	h := &Handler{mcp: c}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	c.EXPECT().List(r.Context()).Return(nil, errors.New("failure")).Once()
	w := httptest.NewRecorder()
	h.List(w, r)
	require.Equal(t, 500, w.Code)
}
