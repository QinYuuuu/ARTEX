package db

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestAssetReadsBunOnly(t *testing.T) {
	d, _ := initTestDB(t)
	// The read path cannot fall back to database/sql.
	store := NewAssetStoreWithDB(&DB{Operator: d.Operator})
	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("read", "fixture", TaskCreateOptions{})
	require.NoError(t, err)
	company, err := d.Companies().UpsertByName("fixture")
	require.NoError(t, err)
	const title = "Owner's ?0"
	var id int64
	var seen string
	err = d.QueryRow(`INSERT INTO assets(
		type,company_id,task_ids,domain,root_domain,ip,c_segment,port,icp,bound_domains,open_ports,
		record_type,record_value,bundle_id,app_name,category,app_description,app_icp,url,service_type,
		service_name,favicon_mmh3,status_code,content_length,page_title,technologies,auth,method,params,extra)
		VALUES ('service',$1,ARRAY[$2]::bigint[],'api.example.org','example.org','192.0.2.7','192.0.2.0/24',443,
		'ICP 1',ARRAY['example.org'],ARRAY['{"port":443}'::jsonb],'A',ARRAY['192.0.2.7'],
		'bundle','name','category','description','ICP 2','https://api.example.org/','http','HTTPS',
		'123',200,5000000000,$3,ARRAY['Example'],ARRAY['{"type":"fixture"}'::jsonb],'GET',
		ARRAY['{"name":"key"}'::jsonb],'{"ok":true}') RETURNING id,last_seen::text`, company, task.ID, title).Scan(&id, &seen)
	require.NoError(t, err)
	node, err := d.Exploration(task.ExplorationID).AddNode(KindFact, map[string]any{"summary": "fixture"}, 0, "confirmed", "worker", []int64{id})
	require.NoError(t, err)
	require.NoError(t, d.Assets().SetTaskAssetSource(task.ID, id, "manual", "fixture", &node))
	port, status, size := 443, 200, int64(5000000000)
	want := &Asset{ID: id, Type: "service", CompanyID: &company, TaskIDs: []int64{task.ID}, Domain: "api.example.org", RootDomain: "example.org",
		IP: "192.0.2.7", CSegment: "192.0.2.0/24", Port: &port, ICP: "ICP 1", BoundDomains: []string{"example.org"},
		OpenPorts: []map[string]any{{"port": float64(443)}}, RecordType: "A", RecordValue: []string{"192.0.2.7"},
		BundleID: "bundle", AppName: "name", Category: "category", AppDescription: "description", AppICP: "ICP 2",
		URL: "https://api.example.org/", ServiceType: "http", ServiceName: "HTTPS", FaviconMMH3: "123", StatusCode: &status, ContentLength: &size,
		PageTitle: title, Technologies: []string{"Example"}, Auth: []map[string]any{{"type": "fixture"}}, Method: "GET",
		Params: []map[string]any{{"name": "key"}}, Extra: map[string]any{"ok": true}, LastSeen: seen}
	rows, err := store.GetByIDs([]int64{id, id})
	require.NoError(t, err)
	require.Equal(t, []*Asset{want}, rows)
	rows, err = store.QueryByCompany(company, "", 0, 0)
	require.NoError(t, err)
	require.Equal(t, []*Asset{want}, rows)
	want.TaskSource, want.TaskSourceSummary, want.TaskSourceNodeID = "manual", "fixture", &node
	before := d.BunDB.DBStats().Queries
	rows, err = store.QueryByTask(task.ID, "service", 0, 0)
	require.NoError(t, err)
	require.Equal(t, uint32(1), d.BunDB.DBStats().Queries-before)
	require.Equal(t, []*Asset{want}, rows)
	const dsl = `title=="Owner's ?0" AND (tech==Example OR port==80)`
	rows, err = store.QueryDSL(dsl, "service", task.ID, 10, 0)
	require.NoError(t, err)
	require.Equal(t, []*Asset{want}, rows)
	n, err := store.CountDSL(dsl, "service", task.ID)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	var findingID int64
	err = d.QueryRow("INSERT INTO findings(task_id,node_id,asset_ids) VALUES ($1,$2,jsonb_build_array($3::bigint)) RETURNING id", task.ID, node, id).Scan(&findingID)
	require.NoError(t, err)
	meta, err := store.FindingMetaByNodeID(task.ID)
	require.NoError(t, err)
	require.Equal(t, FindingMeta{ID: findingID, Status: "pending", AssetIDs: []int64{id}}, meta[node])
}

func TestAssetReadsKeepFiltersAcrossDSLAlternatives(t *testing.T) {
	d, _ := initTestDB(t)
	store := NewAssetStoreWithDB(&DB{Operator: d.Operator})
	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("read", "fixture", TaskCreateOptions{})
	require.NoError(t, err)
	_, err = d.Exec(`INSERT INTO assets(type,domain,root_domain,task_ids) VALUES
		('root_domain','other.example','other.example','{}'),
		('subdomain','other.example','example',ARRAY[$1]::bigint[]),
		('root_domain','own.example','own.example',ARRAY[$1]::bigint[])`, task.ID)
	require.NoError(t, err)
	_, err = store.TaskScopes().Upsert(t.Context(), dto.TaskScope{TaskID: task.ID, Kind: "root_domain", Domain: "own.example"})
	require.NoError(t, err)
	const filter = "domain==other.example OR domain==own.example"
	n, err := store.CountDSL(filter, "root_domain", task.ID)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	for _, read := range []func(string, string, int64, int, int) ([]*Asset, error){store.QueryDSL, store.QueryDSLInScope} {
		rows, err := read(filter, "root_domain", task.ID, 0, -1)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, "own.example", rows[0].Domain)
		require.Nil(t, rows[0].RecordValue)
		require.Nil(t, rows[0].CompanyID)
		require.Nil(t, rows[0].Port)
		require.Equal(t, []string{}, rows[0].BoundDomains)
		require.Equal(t, []map[string]any{}, rows[0].Auth)
	}
	_, err = store.CountDSL("domain==own.example\x00", "", 0)
	require.Error(t, err)
	_, err = store.QueryByType("root_domain\x00", 1, 0)
	require.Error(t, err)
	rows, err := store.QueryByType("", 0, 0)
	require.NoError(t, err)
	require.Nil(t, rows)
}

func TestAssetReadsUseCallerTransaction(t *testing.T) {
	d, _ := initTestDB(t)
	enabled := false
	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("read", "fixture", TaskCreateOptions{CoverageEnabled: &enabled})
	require.NoError(t, err)
	tx, err := d.Core.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer tx.Rollback()
	store := &assetStoreImpl{core: tx}
	var id int64
	err = tx.QueryRow(`INSERT INTO assets(type,domain,root_domain,task_ids)
		VALUES ('root_domain','example.org','example.org',ARRAY[?]::bigint[]) RETURNING id`, task.ID).Scan(&id)
	require.NoError(t, err)
	_, err = store.TaskScopes().Upsert(t.Context(), dto.TaskScope{TaskID: task.ID, Kind: "root_domain", Domain: "example.org"})
	require.NoError(t, err)
	require.False(t, store.CoverageEnabled(task.ID))
	counts, err := store.CountsByTypeForTask(task.ID)
	require.NoError(t, err)
	require.Equal(t, map[string]int{"root_domain": 1}, counts)
	records, err := store.GetByIDsInScope(task.ID, []int64{id})
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Equal(t, "system", records[0].TaskSource)
	cov, err := store.TaskCoverage(task.ID, task.ExplorationID)
	require.NoError(t, err)
	require.Equal(t, 1, cov.ScopeRows)
	require.Equal(t, 1, cov.Denominator)
	page, total, err := store.ListUntestedAssets(task.ID, task.ExplorationID, "root_domain", 0, -1)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, []CoverageAsset{{ID: id, Type: "root_domain", Label: "example.org"}}, page)
	hosts, err := store.HostsByTask(task.ID)
	require.NoError(t, err)
	require.Equal(t, []string{"example.org"}, hosts)
	hosts, err = store.HostsForTaskDeletion(task.ID, task.ExplorationID)
	require.NoError(t, err)
	require.Equal(t, []string{"example.org"}, hosts)
	require.NoError(t, tx.Rollback())
	counts, err = d.Assets().CountsByType()
	require.NoError(t, err)
	require.Equal(t, map[string]int{}, counts)
}

func TestAssetReadsBatchGraphConnectors(t *testing.T) {
	d, _ := initTestDB(t)
	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("graph", "fixture", TaskCreateOptions{})
	require.NoError(t, err)
	store := NewAssetStoreWithDB(&DB{Operator: d.Operator})
	var edges []CoverageGraphEdge
	for _, root := range []string{"one.example", "two.example", "missing.example"} {
		domain := "child." + root
		var child int64
		err = d.QueryRow("INSERT INTO assets(type,domain,root_domain) VALUES ('subdomain',$1,$2) RETURNING id", domain, root).Scan(&child)
		require.NoError(t, err)
		_, err = store.TaskScopes().Upsert(t.Context(), dto.TaskScope{TaskID: task.ID, Kind: "subdomain", Domain: domain})
		require.NoError(t, err)
		if root == "missing.example" {
			edges = append(edges, CoverageGraphEdge{Src: assetKey(child), Dst: "r:" + root})
			continue
		}
		company, err := d.Companies().UpsertByName(root)
		require.NoError(t, err)
		var parent int64
		err = d.QueryRow("INSERT INTO assets(type,domain,company_id) VALUES ('root_domain',$1,$2) RETURNING id", root, company).Scan(&parent)
		require.NoError(t, err)
		edges = append(edges, CoverageGraphEdge{Src: assetKey(child), Dst: assetKey(parent)}, CoverageGraphEdge{Src: assetKey(parent), Dst: companyKey(company)})
	}
	before := d.BunDB.DBStats().Queries
	graph, err := store.BuildCoverageGraph(task.ID, task.ExplorationID)
	require.NoError(t, err)
	require.Equal(t, uint32(3), d.BunDB.DBStats().Queries-before)
	require.Len(t, graph.Nodes, 8)
	require.ElementsMatch(t, edges, graph.Edges)
	for _, node := range graph.Nodes {
		require.Equal(t, node.Kind == "subdomain", node.InScope)
	}
}
