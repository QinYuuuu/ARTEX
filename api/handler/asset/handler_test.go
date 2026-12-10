package asset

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

func request(fn http.HandlerFunc, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	fn(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestListQueryAndJSON(t *testing.T) {
	for _, tc := range []struct {
		query string
		want  dto.AssetQuery
	}{
		{"?type=ip&company_id=7&task_id=8&limit=999&offset=-1&dsl=example", dto.AssetQuery{Type: "ip", CompanyID: 7, TaskID: 8, Limit: 999, Offset: -1, DSL: "example"}},
		{"?company_id=no&task_id=no&limit=no&offset=no", dto.AssetQuery{}},
	} {
		m := mocks.NewMockAsset(t)
		h := &Handler{assets: m}
		m.On("List", mock.Anything, tc.want).Return(dto.AssetPage{Assets: []*dto.Asset{}}, nil).Once()
		w := request(h.List, "GET", "/api/assets"+tc.query, "")
		require.Equal(t, 200, w.Code)
		require.Equal(t, "application/json", w.Header().Get("Content-Type"))
		require.JSONEq(t, `{"count":0,"total":0,"assets":[]}`, w.Body.String())
	}
	t.Run("nullable fields and zero pointers", func(t *testing.T) {
		m := mocks.NewMockAsset(t)
		h := &Handler{assets: m}
		m.On("List", mock.Anything, dto.AssetQuery{}).Return(dto.AssetPage{Count: 1, Total: 5, Assets: []*dto.Asset{{ID: 3, Type: "service", StatusCode: new(int), ContentLength: new(int64), LastSeen: "timestamp"}}}, nil).Once()
		w := request(h.List, "GET", "/api/assets", "")
		require.JSONEq(t, `{"count":1,"total":5,"assets":[{"id":3,"type":"service","task_ids":null,"status_code":0,"content_length":0,"last_seen":"timestamp"}]}`, w.Body.String())
	})
}

func TestCountsProtocol(t *testing.T) {
	for _, tc := range []struct {
		query  string
		taskID int64
	}{{"", 0}, {"?task_id=bad", 0}, {"?task_id=7", 7}, {"?task_id=-1", -1}} {
		m := mocks.NewMockAsset(t)
		h := &Handler{assets: m}
		m.On("Counts", mock.Anything, tc.taskID).Return(map[string]int{"ip": 2, "app": 0}, nil).Once()
		w := request(h.Counts, "GET", "/api/assets/counts"+tc.query, "")
		require.Equal(t, 200, w.Code)
		require.JSONEq(t, `{"ip":2,"app":0}`, w.Body.String())
	}
}

func TestMutationProtocol(t *testing.T) {
	t.Run("insert preserves values and per-item results", func(t *testing.T) {
		m := mocks.NewMockAsset(t)
		h := &Handler{assets: m}
		m.On("Ready", mock.Anything).Return(nil).Once()
		in := dto.AssetInsert{TaskID: 7, Assets: []dto.AssetInput{
			{Type: "ip", IP: "192.0.2.1", OpenPorts: []dto.AssetPortService{{Port: 80, Service: "http"}}},
			{Type: "service", URL: "https://example.com", ServiceIP: "192.0.2.1", StatusCode: new(int), ContentLength: new(int64)},
			{Type: "unknown"},
		}}
		m.On("Insert", mock.Anything, in).Return(dto.AssetInsertResult{Results: []dto.AssetInsertItem{{Index: 0, ID: 9, Type: "ip"}}, Errors: []dto.AssetInsertError{{Index: 2, Error: "unknown type: unknown"}}}, nil).Once()
		w := request(h.Insert, "POST", "/api/assets", `{"task_id":7,"assets":[{"type":"ip","ip":"192.0.2.1","open_ports":[{"port":80,"service":"http"}]},{"type":"service","url":"https://example.com","service_ip":"192.0.2.1","status_code":0,"content_length":0},{"type":"unknown"}]}`)
		require.Equal(t, 200, w.Code)
		require.JSONEq(t, `{"results":[{"index":0,"id":9,"type":"ip"}],"errors":[{"index":2,"error":"unknown type: unknown"}]}`, w.Body.String())
	})
	for _, body := range []string{`{}`, `null`, `{} {}`} {
		t.Run("empty insert "+body, func(t *testing.T) {
			m := mocks.NewMockAsset(t)
			h := &Handler{assets: m}
			m.On("Ready", mock.Anything).Return(nil).Once()
			m.On("Insert", mock.Anything, dto.AssetInsert{}).Return(dto.AssetInsertResult{}, nil).Once()
			w := request(h.Insert, "POST", "/api/assets", body)
			require.Equal(t, 200, w.Code)
			require.JSONEq(t, `{"results":null,"errors":null}`, w.Body.String())
		})
	}
	t.Run("delete forwards ids", func(t *testing.T) {
		m := mocks.NewMockAsset(t)
		h := &Handler{assets: m}
		m.On("Ready", mock.Anything).Return(nil).Once()
		m.On("Delete", mock.Anything, []int64{7, 7, -1}).Return(int64(1), nil).Once()
		w := request(h.Delete, "DELETE", "/api/assets", `{"ids":[7,7,-1]}`)
		require.Equal(t, 200, w.Code)
		require.JSONEq(t, `{"deleted":1}`, w.Body.String())
	})
}

func TestMutationDecodeAndAvailability(t *testing.T) {
	for _, action := range []string{"insert", "delete"} {
		for _, unavailable := range []bool{false, true} {
			for _, body := range []string{"", "{", `{"task_id":"7","ids":["7"]}`} {
				m := mocks.NewMockAsset(t)
				h := &Handler{assets: m}
				var err error
				if unavailable {
					err = apperrors.New(apperrors.Unavailable, "database unavailable")
				}
				m.On("Ready", mock.Anything).Return(err).Once()
				fn := h.Insert
				if action == "delete" {
					fn = h.Delete
				}
				w := request(fn, "POST", "/api/assets", body)
				if unavailable {
					require.Equal(t, 503, w.Code)
					require.JSONEq(t, `{"error":"database unavailable"}`, w.Body.String())
				} else {
					require.Equal(t, 400, w.Code)
					require.Contains(t, w.Body.String(), `"error":"invalid JSON: `)
				}
			}
		}
	}
}

func TestErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{apperrors.New(apperrors.Invalid, "invalid"), 400},
		{apperrors.New(apperrors.Unavailable, "offline"), 503},
		{errors.New("database failure"), 500},
	} {
		for _, method := range []string{"List", "Counts", "Insert", "Delete"} {
			m := mocks.NewMockAsset(t)
			h := &Handler{assets: m}
			var fn http.HandlerFunc
			switch method {
			case "List":
				fn = h.List
				m.On(method, mock.Anything, dto.AssetQuery{}).Return(dto.AssetPage{}, tc.err).Once()
			case "Counts":
				fn = h.Counts
				m.On(method, mock.Anything, int64(0)).Return(nil, tc.err).Once()
			case "Insert":
				fn = h.Insert
				m.On("Ready", mock.Anything).Return(nil).Once()
				m.On(method, mock.Anything, dto.AssetInsert{}).Return(dto.AssetInsertResult{}, tc.err).Once()
			case "Delete":
				fn = h.Delete
				m.On("Ready", mock.Anything).Return(nil).Once()
				m.On(method, mock.Anything, []int64(nil)).Return(int64(0), tc.err).Once()
			}
			w := request(fn, "POST", "/api/assets", `{}`)
			require.Equal(t, tc.status, w.Code)
			require.Contains(t, w.Body.String(), tc.err.Error())
		}
	}
}
