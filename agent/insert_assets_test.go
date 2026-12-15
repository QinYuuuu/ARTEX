package agent

import (
	"encoding/json"
	"errors"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func assetTools(t *testing.T) (*ToolSet, *mockdb.MockAssetStore) {
	t.Helper()
	assets := mockdb.NewMockAssetStore(t)
	gate := mockcomponent.NewMockAssetIntercept(t)
	gate.EXPECT().CheckAssetInputs(mock.Anything, mock.Anything, mock.Anything).Return(nil).Once()
	tools := &ToolSet{assets: assets, assetIntercept: gate}
	return tools, assets
}

func callInsertAssets(t *testing.T, tools *ToolSet, payload, expected string) {
	t.Helper()
	res, err := tools.insertAssets().Call(t.Context(), json.RawMessage(payload), nil)
	require.NoError(t, err)
	require.JSONEq(t, expected, res.Flatten())
}

func TestInsertAssetsSubdomainSideEffects(t *testing.T) {
	tools, assets := assetTools(t)
	const taskID int64 = 17
	tools.SetTaskID(taskID)
	scopes := mockdb.NewMockTaskScopeStore(t)
	tools.scopes = scopes

	assets.EXPECT().UpsertSubdomain(db.UpsertSubdomainReq{
		Domain: "sub.example.org", RecordType: "A", RecordValue: []string{"192.0.2.1"}, TaskID: taskID,
	}).Return(42, nil).Once()
	assets.EXPECT().SetTaskAssetSource(taskID, int64(42), "agent", "Agent 通过 insert_assets 登记", (*int64)(nil)).Return(nil).Once()
	scopes.EXPECT().Upsert(mock.Anything, dto.TaskScope{TaskID: taskID, Kind: "subdomain", Domain: "sub.example.org"}).Return(true, nil).Once()

	// Only the runtime task ID is authoritative. Derived rows belong to the store.
	callInsertAssets(t, tools, `{"task_id":999,"assets":[
		{"type":"subdomain","domain":"sub.example.org","record_type":"A","record_value":["192.0.2.1"]}
	]}`, `{"results":[{"index":0,"id":42,"type":"subdomain"}],"errors":null}`)
	require.EqualValues(t, 1, tools.writes.Assets)
}

func TestInsertAssetsMultiIPSubdomain(t *testing.T) {
	tools, assets := assetTools(t)
	assets.EXPECT().UpsertSubdomain(db.UpsertSubdomainReq{
		Domain: "multi.example.org", RecordType: "A", RecordValue: []string{"192.0.2.1", "192.0.2.2"},
	}).Return(12, nil).Once()
	callInsertAssets(t, tools, `{"assets":[
		{"type":"subdomain","domain":"multi.example.org","record_type":"A","record_value":["192.0.2.1","192.0.2.2"]}
	]}`, `{"results":[{"index":0,"id":12,"type":"subdomain"}],"errors":null}`)
}

func TestInsertAssetsHTTPServiceTechnologies(t *testing.T) {
	tools, assets := assetTools(t)
	status := 200
	assets.EXPECT().UpsertHTTPService(db.UpsertHTTPServiceReq{
		URL: "https://example.org", IP: "192.0.2.3", Technologies: []string{"Nginx", "Vue.js", "Cloudflare"},
		StatusCode: &status, PageTitle: "Tech Test Site",
	}).Return(13, nil).Once()
	callInsertAssets(t, tools, `{"task_id":888,"assets":[
		{"type":"service","url":"https://example.org","service_ip":"192.0.2.3","technologies":["Nginx","Vue.js","Cloudflare"],"status_code":200,"page_title":"Tech Test Site"}
	]}`, `{"results":[{"index":0,"id":13,"type":"service"}],"errors":null}`)
}

func TestInsertAssetsOtherService(t *testing.T) {
	tools, assets := assetTools(t)
	assets.EXPECT().UpsertOtherService(db.UpsertOtherServiceReq{
		IP: "192.0.2.4", Domain: "db.example.org", Port: 3306, ServiceName: "mysql",
	}).Return(14, nil).Once()
	callInsertAssets(t, tools, `{"assets":[
		{"type":"service","ip":"192.0.2.4","domain":"db.example.org","port":3306,"service_name":"mysql"}
	]}`, `{"results":[{"index":0,"id":14,"type":"service"}],"errors":null}`)
}

func TestInsertAssetsMixedBatch(t *testing.T) {
	tools, assets := assetTools(t)
	assets.EXPECT().UpsertRootDomain(db.UpsertRootDomainReq{Domain: "example.org"}).Return(51, nil).Once()
	assets.EXPECT().UpsertSubdomain(db.UpsertSubdomainReq{Domain: "sub.example.org", RecordType: "A", RecordValue: []string{"192.0.2.5"}}).Return(15, nil).Once()
	assets.EXPECT().UpsertHTTPService(db.UpsertHTTPServiceReq{URL: "https://example.org/api", IP: "192.0.2.5"}).Return(64, nil).Once()
	assets.EXPECT().UpsertEndpoint(db.UpsertEndpointReq{URL: "https://example.org/api/users", Method: "GET"}).Return(28, nil).Once()
	callInsertAssets(t, tools, `{"assets":[
		{"type":"root_domain","domain":"example.org"},
		{"type":"subdomain","domain":"sub.example.org","record_type":"A","record_value":["192.0.2.5"]},
		{"type":"service","url":"https://example.org/api","ip":"192.0.2.5"},
		{"type":"endpoint","url":"https://example.org/api/users","method":"GET"}
	]}`, `{"results":[
		{"index":0,"id":51,"type":"root_domain"},{"index":1,"id":15,"type":"subdomain"},
		{"index":2,"id":64,"type":"service"},{"index":3,"id":28,"type":"endpoint"}
	],"errors":null}`)
	require.EqualValues(t, 4, tools.writes.Assets)
}

func TestInsertAssetsReturnsStoreIDOnRepeat(t *testing.T) {
	tools, assets := assetTools(t)
	assets.EXPECT().UpsertRootDomain(db.UpsertRootDomainReq{Domain: "example.org"}).Return(81, nil).Twice()
	callInsertAssets(t, tools, `{"assets":[{"type":"root_domain","domain":"example.org"},{"type":"root_domain","domain":"example.org"}]}`,
		`{"results":[{"index":0,"id":81,"type":"root_domain"},{"index":1,"id":81,"type":"root_domain"}],"errors":null}`)
}

func TestInsertAssetsRejectsHostnameIPPerItem(t *testing.T) {
	tools, assets := assetTools(t)
	assets.EXPECT().UpsertRootDomain(db.UpsertRootDomainReq{Domain: "example.org"}).Return(11, nil).Once()
	assets.EXPECT().UpsertIP(db.UpsertIPReq{IP: "cdn.example.org"}).Return(0, errors.New("cdn.example.org 请使用 type=subdomain 和 A/AAAA")).Once()
	assets.EXPECT().UpsertIP(db.UpsertIPReq{IP: "192.0.2.6"}).Return(22, nil).Once()
	callInsertAssets(t, tools, `{"assets":[
		{"type":"root_domain","domain":"example.org"},{"type":"ip","ip":"cdn.example.org"},{"type":"ip","ip":"192.0.2.6"}
	]}`, `{"results":[{"index":0,"id":11,"type":"root_domain"},{"index":2,"id":22,"type":"ip"}],
		"errors":[{"index":1,"error":"cdn.example.org 请使用 type=subdomain 和 A/AAAA"}]}`)
	require.EqualValues(t, 2, tools.writes.Assets)
}

func TestListCompaniesUsesCompanyStoreAlone(t *testing.T) {
	companies := mockdb.NewMockCompanyStore(t)
	companies.EXPECT().ListCompanies().Return([]*db.CompanyWithScope{
		{Company: db.Company{ID: 17, Name: "Example"}, AssetCount: 2, Scope: []db.ScopeRule{{Raw: "example.org"}}},
		{Company: db.Company{ID: 18, Name: "Other"}},
	}, nil).Once()
	tools := &ToolSet{companies: companies}
	result, err := tools.listCompanies().Call(t.Context(), json.RawMessage(`{"search":"example"}`), nil)
	require.NoError(t, err)
	require.JSONEq(t, `{"count":1,"companies":[{"id":17,"name":"Example","asset_count":2,"scope":["example.org"]}]}`, result.Flatten())
}

func TestInsertAssetsSkipsRejectedItems(t *testing.T) {
	assets := mockdb.NewMockAssetStore(t)
	gate := mockcomponent.NewMockAssetIntercept(t)
	tools := &ToolSet{assets: assets, assetIntercept: gate, taskID: 17}
	gate.EXPECT().CheckAssetInputs(mock.Anything, int64(17), []dto.AssetInterceptTarget{
		{Type: "service", Domain: "example.test", IP: "192.0.2.1", ServiceIP: "192.0.2.2", URL: "https://example.test", BoundDomains: []string{"other.test"}},
		{Type: "app"},
	}).Return(map[int]string{0: "blocked"}).Once()
	assets.EXPECT().UpsertApp(db.UpsertAppReq{Name: "Example", TaskID: 17}).Return(42, nil).Once()
	assets.EXPECT().SetTaskAssetSource(int64(17), int64(42), "agent", "Agent 通过 insert_assets 登记", (*int64)(nil)).Return(nil).Once()
	callInsertAssets(t, tools, `{"task_id":999,"assets":[
		{"type":"service","domain":"example.test","ip":"192.0.2.1","service_ip":"192.0.2.2","url":"https://example.test","bound_domains":["other.test"]},
		{"type":"app","app_name":"Example"}
	]}`, `{"results":[{"index":1,"id":42,"type":"app"}],"errors":[{"index":0,"error":"blocked"}]}`)
	require.Equal(t, 1, tools.writes.Assets)
}
