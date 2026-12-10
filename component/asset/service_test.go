package asset

import (
	"encoding/json"
	"errors"
	"testing"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestListFiltersAndPagination(t *testing.T) {
	for _, tc := range []struct {
		name          string
		in            dto.AssetQuery
		count, query  string
		args          []any
		limit, offset int
	}{
		{"default", dto.AssetQuery{}, "CountByType", "QueryByType", []any{"root_domain"}, 50, 0},
		{"clamp", dto.AssetQuery{Type: "ip", Limit: 999, Offset: -1}, "CountByType", "QueryByType", []any{"ip"}, 200, 0},
		{"company before task", dto.AssetQuery{CompanyID: 7, TaskID: 8, Limit: 3, Offset: 2}, "CountByCompany", "QueryByCompany", []any{int64(7), ""}, 3, 2},
		{"task", dto.AssetQuery{TaskID: 8, Limit: -5}, "CountByTask", "QueryByTask", []any{int64(8), ""}, 50, 0},
		{"dsl before company", dto.AssetQuery{DSL: `domain="example.com"`, CompanyID: 7, TaskID: 8, Type: "subdomain"}, "CountDSL", "QueryDSL", []any{`domain="example.com"`, "subdomain", int64(8)}, 50, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := mocks.NewMockAssetStore(t)
			s := &service{store: m}
			count := m.On(tc.count, tc.args...).Return(10, nil).Once()
			args := append(append([]any{}, tc.args...), tc.limit, tc.offset)
			row := &db.Asset{ID: 3, Type: "ip", TaskIDs: []int64{}, LastSeen: "2026-12-10", Port: new(int), Extra: map[string]any{"source": "api"}}
			m.On(tc.query, args...).Return([]*db.Asset{row}, nil).Once().NotBefore(count)
			out, err := s.List(t.Context(), tc.in)
			require.NoError(t, err)
			require.Equal(t, 10, out.Total)
			require.Equal(t, 1, out.Count)
			oldJSON, err := json.Marshal(row)
			require.NoError(t, err)
			newJSON, err := json.Marshal(out.Assets[0])
			require.NoError(t, err)
			require.JSONEq(t, string(oldJSON), string(newJSON))
		})
	}
}

func TestListEmptyPagesAndFailures(t *testing.T) {
	for _, tc := range []struct{ total, offset int }{{0, 0}, {4, 4}, {4, 100}} {
		m := mocks.NewMockAssetStore(t)
		m.On("CountByType", "root_domain").Return(tc.total, nil).Once()
		out, err := (&service{store: m}).List(t.Context(), dto.AssetQuery{Offset: tc.offset})
		require.NoError(t, err)
		require.Equal(t, tc.total, out.Total)
		require.NotNil(t, out.Assets)
		require.Empty(t, out.Assets)
	}
	t.Run("invalid DSL does not query", func(t *testing.T) {
		m := mocks.NewMockAssetStore(t)
		_, err := (&service{store: m}).List(t.Context(), dto.AssetQuery{DSL: "("})
		var app *apperrors.Error
		require.ErrorAs(t, err, &app)
		require.Equal(t, apperrors.Invalid, app.Kind)
	})
	for _, stage := range []string{"count", "query"} {
		t.Run(stage, func(t *testing.T) {
			m := mocks.NewMockAssetStore(t)
			failure := errors.New("database failure")
			if stage == "count" {
				m.On("CountByType", "root_domain").Return(0, failure).Once()
			} else {
				m.On("CountByType", "root_domain").Return(1, nil).Once()
				m.On("QueryByType", "root_domain", 50, 0).Return(nil, failure).Once()
			}
			_, err := (&service{store: m}).List(t.Context(), dto.AssetQuery{})
			require.ErrorIs(t, err, failure)
		})
	}
}

func TestCountsAndDelete(t *testing.T) {
	m := mocks.NewMockAssetStore(t)
	s := &service{store: m}
	m.On("CountsByType").Return(map[string]int{"ip": 2}, nil).Twice()
	m.On("CountsByTypeForTask", int64(7)).Return(map[string]int{"ip": 1}, nil).Once()
	for _, id := range []int64{0, -1, 7} {
		out, err := s.Counts(t.Context(), id)
		require.NoError(t, err)
		require.Positive(t, out["ip"])
	}
	_, err := s.Delete(t.Context(), nil)
	require.EqualError(t, err, "ids required")
	ids := []int64{7, 7, -1}
	m.On("DeleteByIDs", ids).Return(int64(1), nil).Once()
	deleted, err := s.Delete(t.Context(), ids)
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)
	failure := errors.New("database failure")
	m.On("DeleteByIDs", []int64{8}).Return(int64(0), failure).Once()
	_, err = s.Delete(t.Context(), []int64{8})
	require.ErrorIs(t, err, failure)
}

func TestInsertPartialSuccessAndSourceOrder(t *testing.T) {
	m := mocks.NewMockAssetStore(t)
	s := &service{store: m}
	first := m.On("UpsertRootDomain", db.UpsertRootDomainReq{Domain: "example.com", TaskID: 7}).Return(int64(11), nil).Once()
	source := m.On("SetTaskAssetSource", int64(7), int64(11), "api", "通过资产 API 登记", (*int64)(nil)).Return(errors.New("source failed")).Once().NotBefore(first)
	failed := m.On("UpsertIP", db.UpsertIPReq{IP: "bad", TaskID: 7}).Return(int64(0), errors.New("invalid ip")).Once().NotBefore(source)
	last := m.On("UpsertApp", db.UpsertAppReq{Name: "app", TaskID: 7}).Return(int64(12), nil).Once().NotBefore(failed)
	m.On("SetTaskAssetSource", int64(7), int64(12), "api", "通过资产 API 登记", (*int64)(nil)).Return(nil).Once().NotBefore(last)
	out, err := s.Insert(t.Context(), dto.AssetInsert{TaskID: 7, Assets: []dto.AssetInput{
		{Type: "root_domain", Domain: "example.com"}, {Type: "unknown"}, {Type: "ip", IP: "bad"}, {Type: "app", AppName: "app"},
	}})
	require.NoError(t, err)
	require.Equal(t, []dto.AssetInsertItem{{Index: 0, ID: 11, Type: "root_domain"}, {Index: 3, ID: 12, Type: "app"}}, out.Results)
	require.Equal(t, []dto.AssetInsertError{{Index: 1, Error: "unknown type: unknown"}, {Index: 2, Error: "invalid ip"}}, out.Errors)
}

func TestInsertFieldMapping(t *testing.T) {
	zero, length := 0, int64(0)
	auth := []map[string]any{{"description": "test"}}
	params := []map[string]any{{"name": "page"}}
	for _, tc := range []struct {
		name, method string
		input        dto.AssetInput
		want         any
	}{
		{"root", "UpsertRootDomain", dto.AssetInput{Type: "root_domain", Domain: "example.com", ICP: "icp"}, db.UpsertRootDomainReq{Domain: "example.com", ICP: "icp"}},
		{"ip", "UpsertIP", dto.AssetInput{Type: "ip", IP: "192.0.2.1", BoundDomains: []string{"example.com"}, OpenPorts: []dto.AssetPortService{{Port: 80, Service: "http"}}}, db.UpsertIPReq{IP: "192.0.2.1", BoundDomains: []string{"example.com"}, OpenPorts: []db.PortService{{Port: 80, Service: "http"}}}},
		{"subdomain", "UpsertSubdomain", dto.AssetInput{Type: "subdomain", Domain: "a.example.com", RecordType: "A", RecordValue: []string{"192.0.2.1"}, ICP: "icp"}, db.UpsertSubdomainReq{Domain: "a.example.com", RecordType: "A", RecordValue: []string{"192.0.2.1"}, ICP: "icp"}},
		{"app", "UpsertApp", dto.AssetInput{Type: "app", AppName: "app", BundleID: "bundle", Category: "category", Description: "description", AppICP: "icp"}, db.UpsertAppReq{Name: "app", BundleID: "bundle", Category: "category", Description: "description", ICP: "icp"}},
		{"http", "UpsertHTTPService", dto.AssetInput{Type: "service", URL: "https://example.com", IP: "fallback", ServiceIP: "192.0.2.1", StatusCode: &zero, ContentLength: &length, PageTitle: "title", FaviconMMH3: "hash", Technologies: []string{"tech"}, Auth: auth}, db.UpsertHTTPServiceReq{URL: "https://example.com", IP: "192.0.2.1", StatusCode: &zero, ContentLength: &length, PageTitle: "title", FaviconMMH3: "hash", Technologies: []string{"tech"}, Auth: auth}},
		{"http fallback", "UpsertHTTPService", dto.AssetInput{Type: "service", URL: "https://example.com", IP: "192.0.2.1"}, db.UpsertHTTPServiceReq{URL: "https://example.com", IP: "192.0.2.1"}},
		{"other", "UpsertOtherService", dto.AssetInput{Type: "service", Domain: "example.com", IP: "192.0.2.1", Port: 22, ServiceName: "ssh", Auth: auth}, db.UpsertOtherServiceReq{Domain: "example.com", IP: "192.0.2.1", Port: 22, ServiceName: "ssh", Auth: auth}},
		{"endpoint", "UpsertEndpoint", dto.AssetInput{Type: "endpoint", URL: "https://example.com/a", Method: "GET", Params: params, ServiceIP: "192.0.2.1", IP: "fallback"}, db.UpsertEndpointReq{URL: "https://example.com/a", Method: "GET", Params: params, IP: "192.0.2.1"}},
		{"endpoint fallback", "UpsertEndpoint", dto.AssetInput{Type: "endpoint", URL: "https://example.com/a", IP: "192.0.2.1"}, db.UpsertEndpointReq{URL: "https://example.com/a", IP: "192.0.2.1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := mocks.NewMockAssetStore(t)
			m.On(tc.method, tc.want).Return(int64(9), nil).Once()
			out, err := (&service{store: m}).Insert(t.Context(), dto.AssetInsert{Assets: []dto.AssetInput{tc.input}})
			require.NoError(t, err)
			require.Equal(t, []dto.AssetInsertItem{{ID: 9, Type: tc.input.Type}}, out.Results)
			require.Nil(t, out.Errors)
			m.AssertNotCalled(t, "SetTaskAssetSource", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		})
	}
}

func TestEmptyInsertAndUnavailable(t *testing.T) {
	m := mocks.NewMockAssetStore(t)
	out, err := (&service{store: m}).Insert(t.Context(), dto.AssetInsert{})
	require.NoError(t, err)
	require.Nil(t, out.Results)
	require.Nil(t, out.Errors)
	s := &service{}
	_, listErr := s.List(t.Context(), dto.AssetQuery{DSL: "("})
	_, countErr := s.Counts(t.Context(), 0)
	_, insertErr := s.Insert(t.Context(), dto.AssetInsert{})
	_, deleteErr := s.Delete(t.Context(), nil)
	for _, err := range []error{listErr, countErr, insertErr, deleteErr} {
		var app *apperrors.Error
		require.ErrorAs(t, err, &app)
		require.Equal(t, apperrors.Unavailable, app.Kind)
		require.EqualError(t, err, "database unavailable")
	}
}
