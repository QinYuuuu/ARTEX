package assetsync

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	clientmock "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/mcpclient"
	"github.com/Autumn-27/artex/builder/mcpclient"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestRunMappingsAndCompanyOrdering(t *testing.T) {
	s, sources, assets, companies := fixture(t)
	row := sourceRow()
	sources.EXPECT().List(mock.Anything).Return([]*db.MCPServer{row}, nil).Once()
	client := clientmock.NewMockScopeSentryClient(t)
	var requestCtx context.Context
	expectClient(t, s, dto.MCPServer(*row), func(ctx context.Context, _ dto.MCPServer) (mcpclient.ScopeSentryClient, error) {
		assertDeadline(t, ctx, 10*time.Minute)
		requestCtx = ctx
		return client, nil
	})
	client.EXPECT().Project(mock.Anything, "project-id").Return(dto.ScopeSentryProject{Name: "Acme", Target: " example.com\n\n 203.0.113.5 \n"}, nil).Once()
	scoped := false
	companies.EXPECT().UpsertByName("Acme").Return(int64(8), nil).Once()
	companies.EXPECT().AddScope(int64(8), []dto.ParsedScope{
		{Kind: "domain", Domain: "example.com", Raw: "example.com"},
		{Kind: "ip", Net: "203.0.113.5/32", Raw: "203.0.113.5"},
	}, "scopesentry:Acme").RunAndReturn(func(int64, []dto.ParsedScope, string) (int, int, error) {
		scoped = true
		return 0, 0, errors.New("legacy ignored scope error")
	}).Once()
	filter := map[string]any{"project": []string{"project-id"}}
	query := func(typ string) dto.ScopeSentryAssetQuery {
		return dto.ScopeSentryAssetQuery{Type: typ, Page: 1, Size: 100, Filter: filter}
	}
	client.EXPECT().Assets(mock.Anything, query("subdomain")).Return([]json.RawMessage{json.RawMessage(`{"host":"a.example.com","type":"A","value":["203.0.113.5"],"ip":["203.0.113.5","bad",""]}`)}, nil).Once()
	assets.EXPECT().UpsertSubdomain(db.UpsertSubdomainReq{Domain: "a.example.com", RecordType: "A", RecordValue: []string{"203.0.113.5"}}).RunAndReturn(func(db.UpsertSubdomainReq) (int64, error) { require.True(t, scoped); return 1, nil }).Once()
	assets.EXPECT().UpsertIP(db.UpsertIPReq{IP: "203.0.113.5", BoundDomains: []string{"a.example.com"}}).Return(int64(2), nil).Once()
	assets.EXPECT().UpsertIP(db.UpsertIPReq{IP: "bad", BoundDomains: []string{"a.example.com"}}).Return(int64(0), errors.New("ignored IP error")).Once()
	client.EXPECT().Assets(mock.Anything, query("asset")).Return([]json.RawMessage{json.RawMessage(`{"service":"http","url":"https://a.example.com","ip":"203.0.113.5","status":200,"title":"title","products":["test"],"icon":"42"}`), json.RawMessage(`{"service":"ssh","domain":"a.example.com","ip":"203.0.113.5","port":"22"}`)}, nil).Once()
	status := 200
	assets.EXPECT().UpsertHTTPService(db.UpsertHTTPServiceReq{URL: "https://a.example.com", IP: "203.0.113.5", StatusCode: &status, PageTitle: "title", Technologies: []string{"test"}, FaviconMMH3: "42"}).Return(int64(3), nil).Once()
	assets.EXPECT().UpsertOtherService(db.UpsertOtherServiceReq{Domain: "a.example.com", IP: "203.0.113.5", Port: 22, ServiceName: "ssh"}).Return(int64(4), nil).Once()
	client.EXPECT().Assets(mock.Anything, query("app")).Return([]json.RawMessage{json.RawMessage(`{"name":"app","category":"test","description":"description","icp":"record"}`)}, nil).Once()
	ingested := false
	assets.EXPECT().UpsertApp(db.UpsertAppReq{Name: "app", Category: "test", Description: "description", ICP: "record"}).RunAndReturn(func(db.UpsertAppReq) (int64, error) { ingested = true; return 5, nil }).Once()
	recomputed := false
	companies.EXPECT().RecomputeAttribution().RunAndReturn(func() error {
		require.True(t, ingested)
		recomputed = true
		return errors.New("legacy ignored attribution error")
	}).Once()
	client.EXPECT().Close().RunAndReturn(func() error { require.True(t, recomputed); return nil }).Once()
	out, err := s.Run(t.Context(), dto.AssetSyncInput{Dimension: "project", Targets: []string{"project-id"}, CreateCompany: true, PageSize: 501})
	require.NoError(t, err)
	require.Equal(t, map[string]int{"subdomain": 1, "ip": 1, "app": 1, "service": 2}, out.Synced)
	require.Equal(t, []string{"Acme"}, out.Companies)
	require.Nil(t, out.Errors)
	require.Nil(t, out.Warnings)
	require.ErrorIs(t, requestCtx.Err(), context.Canceled)
}
func TestRunDiscardsEarlierPagesOnFetchFailure(t *testing.T) {
	s, sources, _, _ := fixture(t)
	row := sourceRow()
	sources.EXPECT().List(mock.Anything).Return([]*db.MCPServer{row}, nil).Once()
	client := clientmock.NewMockScopeSentryClient(t)
	expectClient(t, s, dto.MCPServer(*row), func(context.Context, dto.MCPServer) (mcpclient.ScopeSentryClient, error) { return client, nil })
	filter := map[string]any{"task": []string{"task"}}
	client.EXPECT().Assets(mock.Anything, dto.ScopeSentryAssetQuery{Type: "app", Filter: filter, Page: 1, Size: 1}).Return([]json.RawMessage{json.RawMessage(`{"name":"must not be written"}`)}, nil).Once()
	client.EXPECT().Assets(mock.Anything, dto.ScopeSentryAssetQuery{Type: "app", Filter: filter, Page: 2, Size: 1}).Return(nil, errors.New("page failed")).Once()
	client.EXPECT().Close().Return(nil).Once()
	out, err := s.Run(t.Context(), dto.AssetSyncInput{Dimension: "task", Targets: []string{"task"}, AssetTypes: []string{"unknown", "app"}, PageSize: 1})
	require.NoError(t, err)
	require.Equal(t, []string{"app(task) 拉取失败: page failed"}, out.Errors)
	require.Equal(t, []string{"未知资产类型，已跳过: unknown"}, out.Warnings)
	require.Zero(t, out.Synced["app"])
	require.Nil(t, out.Companies)
}
func TestPageCapAndShortPage(t *testing.T) {
	client := clientmock.NewMockScopeSentryClient(t)
	page := make([]json.RawMessage, 500)
	for i := range page {
		page[i] = json.RawMessage(`{}`)
	}
	for index := 1; index <= 10; index++ {
		client.EXPECT().Assets(mock.Anything, dto.ScopeSentryAssetQuery{Type: "app", Page: index, Size: 500}).Return(page, nil).Once()
	}
	items, truncated, err := pageAll(t.Context(), client, "app", nil, 500)
	require.NoError(t, err)
	require.True(t, truncated)
	require.Len(t, items, syncMaxPerType)
	client.EXPECT().Assets(mock.Anything, dto.ScopeSentryAssetQuery{Type: "app", Page: 1, Size: 100}).Return([]json.RawMessage{json.RawMessage(`{}`)}, nil).Once()
	items, truncated, err = pageAll(t.Context(), client, "app", nil, 100)
	require.NoError(t, err)
	require.False(t, truncated)
	require.Len(t, items, 1)
}
func TestIngestPartialFailuresAndEmptyValues(t *testing.T) {
	_, _, assets, _ := fixture(t)
	counts := map[string]int{"subdomain": 0, "app": 0, "service": 0, "ip": 0}
	for _, typ := range []string{"subdomain", "app", "service"} {
		require.Contains(t, ingest(assets, typ, json.RawMessage(`{`), counts), typ+" 解析失败: ")
	}
	require.Empty(t, ingest(assets, "subdomain", json.RawMessage(`{}`), counts))
	require.Empty(t, ingest(assets, "app", json.RawMessage(`{}`), counts))
	require.Empty(t, ingest(assets, "service", json.RawMessage(`{"service":"http"}`), counts))
	assets.EXPECT().UpsertSubdomain(db.UpsertSubdomainReq{Domain: "bad"}).Return(int64(0), errors.New("write failed")).Once()
	require.Equal(t, "subdomain bad: write failed", ingest(assets, "subdomain", json.RawMessage(`{"host":"bad","ip":["203.0.113.5"]}`), counts))
	assets.EXPECT().UpsertApp(db.UpsertAppReq{Name: "bad"}).Return(int64(0), errors.New("write failed")).Once()
	require.Equal(t, "app bad: write failed", ingest(assets, "app", json.RawMessage(`{"name":"bad"}`), counts))
	assets.EXPECT().UpsertOtherService(db.UpsertOtherServiceReq{IP: "203.0.113.5", Port: 0, ServiceName: "ssh"}).Return(int64(0), errors.New("write failed")).Once()
	require.Equal(t, "service 203.0.113.5:bad: write failed", ingest(assets, "service", json.RawMessage(`{"ip":"203.0.113.5","port":"bad","service":"ssh"}`), counts))
	for _, value := range counts {
		require.Zero(t, value)
	}
}
