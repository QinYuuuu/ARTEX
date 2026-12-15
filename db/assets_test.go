package db

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

// testSetup opens a DB and returns both stores. Only short mode skips the container.
func testSetup(t *testing.T) (*DB, AssetStore, CompanyStore) {
	t.Helper()
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatalf("initialize PostgreSQL: %v", err)
	}
	return d, NewAssetStoreWithDB(d), NewCompanyStoreWithDB(d)
}

// deleteAsset removes one v2 asset by id.
func deleteAsset(d *DB, id int64) {
	d.Exec(`DELETE FROM assets WHERE id = $1`, id)
}

// =====================================================================
// RootDomain
// =====================================================================

func TestUpsertRootDomain(t *testing.T) {
	d, av2, _ := testSetup(t)
	defer d.Close()

	id1, err := av2.UpsertRootDomain(UpsertRootDomainReq{Domain: "roottest.io", ICP: "A12345", TaskID: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer deleteAsset(d, id1)
	if id1 == 0 {
		t.Fatal("expected non-zero id")
	}

	// upsert again — same id (dedup), ICP preserved
	id2, err := av2.UpsertRootDomain(UpsertRootDomainReq{Domain: "roottest.io", TaskID: 2})
	if err != nil {
		t.Fatal(err)
	}
	if id2 != id1 {
		t.Errorf("dedup failed: %d != %d", id2, id1)
	}

	// task_ids should now contain both 1 and 2
	var taskIDs []byte
	d.QueryRow(`SELECT task_ids FROM assets WHERE id = $1`, id1).Scan(&taskIDs)

	// ICP should still be set (COALESCE keeps existing)
	var icp *string
	d.QueryRow(`SELECT icp FROM assets WHERE id = $1`, id1).Scan(&icp)
	if icp == nil || *icp != "A12345" {
		t.Errorf("ICP not preserved: %v", icp)
	}
}

func TestUpsertRootDomainEmpty(t *testing.T) {
	d, av2, _ := testSetup(t)
	defer d.Close()

	_, err := av2.UpsertRootDomain(UpsertRootDomainReq{Domain: ""})
	if err == nil {
		t.Error("expected error for empty domain")
	}
}

// =====================================================================
// IP
// =====================================================================

func TestUpsertIP(t *testing.T) {
	d, av2, _ := testSetup(t)
	defer d.Close()

	id1, err := av2.UpsertIP(UpsertIPReq{
		IP:        "192.168.10.5",
		OpenPorts: []PortService{{Port: 22, Service: "ssh"}, {Port: 80, Service: "http"}},
		TaskID:    1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer deleteAsset(d, id1)

	// c_segment should be 192.168.10.0/24
	var cseg *string
	d.QueryRow(`SELECT c_segment::text FROM assets WHERE id = $1`, id1).Scan(&cseg)
	if cseg == nil || *cseg != "192.168.10.0/24" {
		t.Errorf("c_segment: want 192.168.10.0/24, got %v", cseg)
	}

	// append another port via UpsertIP (merge)
	id2, err := av2.UpsertIP(UpsertIPReq{
		IP:        "192.168.10.5",
		OpenPorts: []PortService{{Port: 443, Service: "https"}},
		TaskID:    2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if id2 != id1 {
		t.Errorf("dedup failed: %d != %d", id2, id1)
	}

	// verify all 3 ports present
	var cnt int
	d.QueryRow(`SELECT cardinality(open_ports) FROM assets WHERE id = $1`, id1).Scan(&cnt)
	if cnt != 3 {
		t.Errorf("open_ports merge: want 3 ports, got %d", cnt)
	}
}

func TestUpsertIPBoundDomains(t *testing.T) {
	d, av2, _ := testSetup(t)
	defer d.Close()

	id, err := av2.UpsertIP(UpsertIPReq{
		IP:           "10.1.2.3",
		BoundDomains: []string{"a.example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer deleteAsset(d, id)

	// append a second domain
	id2, err := av2.UpsertIP(UpsertIPReq{
		IP:           "10.1.2.3",
		BoundDomains: []string{"b.example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if id2 != id {
		t.Errorf("dedup failed: %d != %d", id2, id)
	}

	var cnt int
	d.QueryRow(`SELECT array_length(bound_domains, 1) FROM assets WHERE id = $1`, id).Scan(&cnt)
	if cnt != 2 {
		t.Errorf("bound_domains merge: want 2, got %d", cnt)
	}
}

func TestAppendIPPort(t *testing.T) {
	d, av2, _ := testSetup(t)
	defer d.Close()

	id, err := av2.UpsertIP(UpsertIPReq{IP: "10.9.8.7"})
	if err != nil {
		t.Fatal(err)
	}
	defer deleteAsset(d, id)

	if err := av2.AppendIPPort("10.9.8.7", 3306, "mysql"); err != nil {
		t.Fatal(err)
	}
	if err := av2.AppendIPPort("10.9.8.7", 22, "ssh"); err != nil {
		t.Fatal(err)
	}

	var cnt int
	d.QueryRow(`SELECT cardinality(open_ports) FROM assets WHERE id = $1`, id).Scan(&cnt)
	if cnt != 2 {
		t.Errorf("AppendIPPort: want 2 ports, got %d", cnt)
	}
}

// =====================================================================
// Subdomain
// =====================================================================

func TestUpsertSubdomain(t *testing.T) {
	d, av2, _ := testSetup(t)
	defer d.Close()

	id, err := av2.UpsertSubdomain(UpsertSubdomainReq{
		Domain:      "sub.subdtest.com",
		RecordType:  "A",
		RecordValue: []string{"1.2.3.4"},
		ICP:         "B99",
		TaskID:      1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM assets WHERE domain IN ('sub.subdtest.com', 'subdtest.com') OR ip = '1.2.3.4'`)

	if id == 0 {
		t.Fatal("expected non-zero id")
	}

	// verify root_domain auto-populated
	var rootDomain string
	d.QueryRow(`SELECT COALESCE(root_domain,'') FROM assets WHERE id = $1`, id).Scan(&rootDomain)
	if rootDomain != "subdtest.com" {
		t.Errorf("root_domain: want subdtest.com, got %q", rootDomain)
	}

	// side effect: root domain asset should exist
	var rootCnt int
	d.QueryRow(`SELECT COUNT(*) FROM assets WHERE type = 'root_domain' AND domain = 'subdtest.com'`).Scan(&rootCnt)
	if rootCnt != 1 {
		t.Error("side-effect root domain not created")
	}

	// side effect: IP asset with bound_domain
	var ipCnt int
	d.QueryRow(`SELECT COUNT(*) FROM assets WHERE type = 'ip' AND ip = '1.2.3.4'`).Scan(&ipCnt)
	if ipCnt != 1 {
		t.Error("side-effect IP asset not created")
	}
}

func TestUpsertSubdomainDedup(t *testing.T) {
	d, av2, _ := testSetup(t)
	defer d.Close()

	id1, err := av2.UpsertSubdomain(UpsertSubdomainReq{Domain: "dedup.subdtest2.net", RecordType: "A", RecordValue: []string{"5.5.5.5"}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM assets WHERE domain IN ('dedup.subdtest2.net', 'subdtest2.net') OR ip = '5.5.5.5'`)

	id2, err := av2.UpsertSubdomain(UpsertSubdomainReq{Domain: "dedup.subdtest2.net", RecordType: "A", RecordValue: []string{"5.5.5.5"}})
	if err != nil {
		t.Fatal(err)
	}
	if id2 != id1 {
		t.Errorf("subdomain dedup failed: %d vs %d", id2, id1)
	}
}

// =====================================================================
// App
// =====================================================================

func TestUpsertAppByBundle(t *testing.T) {
	d, av2, _ := testSetup(t)
	defer d.Close()

	id1, err := av2.UpsertApp(UpsertAppReq{Name: "MyApp", BundleID: "com.example.myapp", Category: "tools"})
	if err != nil {
		t.Fatal(err)
	}
	defer deleteAsset(d, id1)

	// dedup by bundle
	id2, err := av2.UpsertApp(UpsertAppReq{Name: "MyApp Updated", BundleID: "com.example.myapp"})
	if err != nil {
		t.Fatal(err)
	}
	if id2 != id1 {
		t.Errorf("app bundle dedup failed: %d vs %d", id2, id1)
	}
}

func TestUpsertAppByName(t *testing.T) {
	d, av2, _ := testSetup(t)
	defer d.Close()

	id1, err := av2.UpsertApp(UpsertAppReq{Name: "UniqueAppNoBundle", Category: "utility"})
	if err != nil {
		t.Fatal(err)
	}
	defer deleteAsset(d, id1)

	id2, err := av2.UpsertApp(UpsertAppReq{Name: "UniqueAppNoBundle"})
	if err != nil {
		t.Fatal(err)
	}
	if id2 != id1 {
		t.Errorf("app name dedup failed: %d vs %d", id2, id1)
	}
}

// =====================================================================
// HTTPService
// =====================================================================

func TestUpsertHTTPService(t *testing.T) {
	d, av2, _ := testSetup(t)
	defer d.Close()

	sc := 200
	cl := int64(1024)
	id1, err := av2.UpsertHTTPService(UpsertHTTPServiceReq{
		URL:           "https://www.httptest.example.com/",
		Technologies:  []string{"nginx", "vue"},
		StatusCode:    &sc,
		ContentLength: &cl,
		PageTitle:     "Test Site",
		TaskID:        1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM assets WHERE url = 'https://www.httptest.example.com' OR domain = 'www.httptest.example.com' OR domain = 'httptest.example.com'`)

	if id1 == 0 {
		t.Fatal("expected non-zero id")
	}

	// verify technology was stored
	var techCnt int
	d.QueryRow(`SELECT array_length(technologies, 1) FROM assets WHERE id = $1`, id1).Scan(&techCnt)
	if techCnt != 2 {
		t.Errorf("technologies: want 2, got %d", techCnt)
	}

	// upsert again with additional tech → should merge (append)
	id2, err := av2.UpsertHTTPService(UpsertHTTPServiceReq{
		URL:          "https://www.httptest.example.com/",
		Technologies: []string{"react", "webpack"},
		TaskID:       2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if id2 != id1 {
		t.Errorf("http service dedup failed: %d vs %d", id2, id1)
	}

	d.QueryRow(`SELECT array_length(technologies, 1) FROM assets WHERE id = $1`, id1).Scan(&techCnt)
	if techCnt != 4 {
		t.Errorf("technologies merge: want 4, got %d", techCnt)
	}
}

func TestUpsertHTTPServiceAuthAppend(t *testing.T) {
	d, av2, _ := testSetup(t)
	defer d.Close()

	auth1 := []map[string]any{{"type": "basic", "username": "admin", "password": "pass"}}
	id1, err := av2.UpsertHTTPService(UpsertHTTPServiceReq{
		URL:    "http://authtest.example.org/",
		Auth:   auth1,
		TaskID: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM assets WHERE url = 'http://authtest.example.org' OR domain IN ('authtest.example.org', 'example.org')`)

	auth2 := []map[string]any{{"type": "bearer", "token": "tok123"}}
	id2, err := av2.UpsertHTTPService(UpsertHTTPServiceReq{
		URL:    "http://authtest.example.org/",
		Auth:   auth2,
		TaskID: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if id2 != id1 {
		t.Errorf("dedup failed: %d vs %d", id2, id1)
	}

	// auth should have 2 items now
	var authCnt int
	d.QueryRow(`SELECT cardinality(auth) FROM assets WHERE id = $1`, id1).Scan(&authCnt)
	if authCnt != 2 {
		t.Errorf("auth append: want 2, got %d", authCnt)
	}
}

// =====================================================================
// OtherService
// =====================================================================

func TestUpsertOtherService(t *testing.T) {
	d, av2, _ := testSetup(t)
	defer d.Close()

	id1, err := av2.UpsertOtherService(UpsertOtherServiceReq{
		IP:          "172.16.0.1",
		Port:        22,
		ServiceName: "ssh",
		TaskID:      1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM assets WHERE (type = 'service' AND service_name = 'ssh' AND ip = '172.16.0.1') OR (type = 'ip' AND ip = '172.16.0.1')`)

	if id1 == 0 {
		t.Fatal("expected non-zero id")
	}

	// dedup
	id2, err := av2.UpsertOtherService(UpsertOtherServiceReq{
		IP:          "172.16.0.1",
		Port:        22,
		ServiceName: "ssh",
	})
	if err != nil {
		t.Fatal(err)
	}
	if id2 != id1 {
		t.Errorf("other service dedup failed: %d vs %d", id2, id1)
	}

	// side-effect: IP asset should have port 22 in open_ports
	var cnt int
	d.QueryRow(`SELECT cardinality(open_ports) FROM assets WHERE type='ip' AND ip='172.16.0.1'`).Scan(&cnt)
	if cnt == 0 {
		t.Error("side-effect: IP open_ports not populated")
	}
}

func TestUpsertOtherServiceAuthAppend(t *testing.T) {
	d, av2, _ := testSetup(t)
	defer d.Close()

	auth1 := []map[string]any{{"username": "admin", "password": "secret"}}
	id1, err := av2.UpsertOtherService(UpsertOtherServiceReq{
		IP:          "10.5.5.5",
		Port:        3306,
		ServiceName: "mysql",
		Auth:        auth1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM assets WHERE (type = 'service' AND ip = '10.5.5.5') OR (type = 'ip' AND ip = '10.5.5.5')`)

	auth2 := []map[string]any{{"username": "root", "password": "root"}}
	id2, err := av2.UpsertOtherService(UpsertOtherServiceReq{
		IP:          "10.5.5.5",
		Port:        3306,
		ServiceName: "mysql",
		Auth:        auth2,
	})
	if err != nil || id2 != id1 {
		t.Fatalf("dedup or error: %v, ids %d vs %d", err, id2, id1)
	}

	var authCnt int
	d.QueryRow(`SELECT cardinality(auth) FROM assets WHERE id = $1`, id1).Scan(&authCnt)
	if authCnt != 2 {
		t.Errorf("auth append: want 2, got %d", authCnt)
	}
}

// =====================================================================
// Endpoint
// =====================================================================

func TestUpsertEndpoint(t *testing.T) {
	d, av2, _ := testSetup(t)
	defer d.Close()

	params1 := []map[string]any{{"location": "query", "name": "id", "value": "1"}}
	id1, err := av2.UpsertEndpoint(UpsertEndpointReq{
		URL:    "https://api.eptest.com/users?id=1",
		Method: "GET",
		Params: params1,
		TaskID: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM assets WHERE url LIKE '%eptest.com%' OR domain IN ('api.eptest.com', 'eptest.com')`)

	if id1 == 0 {
		t.Fatal("expected non-zero id")
	}

	// dedup (same URL + method = same endpoint)
	id2, err := av2.UpsertEndpoint(UpsertEndpointReq{
		URL:    "https://api.eptest.com/users?id=1",
		Method: "GET",
		Params: []map[string]any{{"location": "query", "name": "filter", "value": "active"}},
		TaskID: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if id2 != id1 {
		t.Errorf("endpoint dedup failed: %d vs %d", id2, id1)
	}

	// params should be merged (2 distinct params)
	var paramCnt int
	d.QueryRow(`SELECT cardinality(params) FROM assets WHERE id = $1`, id1).Scan(&paramCnt)
	if paramCnt != 2 {
		t.Errorf("params merge: want 2, got %d", paramCnt)
	}
}

func TestUpsertEndpointRequiredFields(t *testing.T) {
	d, av2, _ := testSetup(t)
	defer d.Close()

	_, err := av2.UpsertEndpoint(UpsertEndpointReq{URL: "", Method: "GET"})
	if err == nil {
		t.Error("expected error for empty URL")
	}

	_, err = av2.UpsertEndpoint(UpsertEndpointReq{URL: "https://example.com/", Method: ""})
	if err == nil {
		t.Error("expected error for empty method")
	}
}

// =====================================================================
// Query helpers
// =====================================================================

func TestQueryByType(t *testing.T) {
	d, av2, _ := testSetup(t)
	defer d.Close()

	id, err := av2.UpsertRootDomain(UpsertRootDomainReq{Domain: "querytest.example.net"})
	if err != nil {
		t.Fatal(err)
	}
	defer deleteAsset(d, id)

	assets, err := av2.QueryByType("root_domain", 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range assets {
		if a.ID == id {
			found = true
		}
	}
	if !found {
		t.Error("QueryByType: inserted asset not found")
	}
}

// TestDeleteByTaskID: 独有资产被删,与其他任务共享的资产仅解除关联(保留),host 反查正确。
func TestDeleteByTaskID(t *testing.T) {
	d, av2, _ := testSetup(t)
	defer d.Close()

	const taskA = int64(90001)
	const taskB = int64(90002)
	// solo:仅属 taskA
	solo, err := av2.UpsertRootDomain(UpsertRootDomainReq{Domain: "solo-del.test", TaskID: taskA})
	if err != nil {
		t.Fatal(err)
	}
	defer deleteAsset(d, solo)
	// shared:先 taskA 再 taskB → task_ids={A,B}
	shared, err := av2.UpsertRootDomain(UpsertRootDomainReq{Domain: "shared-del.test", TaskID: taskA})
	if err != nil {
		t.Fatal(err)
	}
	defer deleteAsset(d, shared)
	if _, err := av2.UpsertRootDomain(UpsertRootDomainReq{Domain: "shared-del.test", TaskID: taskB}); err != nil {
		t.Fatal(err)
	}

	// host 反查(删资产前):应含两个域名
	hosts, err := av2.HostsByTask(taskA)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(hosts, "solo-del.test") || !slices.Contains(hosts, "shared-del.test") {
		t.Fatalf("HostsByTask 缺 host: %v", hosts)
	}

	n, err := av2.DeleteByTaskID(taskA)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("DeleteByTaskID: 应删 1 个独有资产,实删 %d", n)
	}
	// solo 已删
	if a, _ := av2.GetByIDs([]int64{solo}); len(a) != 0 {
		t.Fatalf("solo 资产应被删除")
	}
	// shared 保留,且 task_ids 只剩 taskB
	sa, _ := av2.GetByIDs([]int64{shared})
	if len(sa) != 1 {
		t.Fatalf("shared 资产应保留")
	}
	if slices.Contains(sa[0].TaskIDs, taskA) || !slices.Contains(sa[0].TaskIDs, taskB) {
		t.Fatalf("shared task_ids 应解除 A 保留 B,得 %v", sa[0].TaskIDs)
	}
}

func TestQueryByTask(t *testing.T) {
	d, av2, _ := testSetup(t)
	defer d.Close()

	const taskID = int64(99999)
	id, err := av2.UpsertRootDomain(UpsertRootDomainReq{Domain: "taskquery.net", TaskID: taskID})
	if err != nil {
		t.Fatal(err)
	}
	defer deleteAsset(d, id)

	assets, err := av2.QueryByTask(taskID, "", 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range assets {
		if a.ID == id {
			found = true
		}
	}
	if !found {
		t.Error("QueryByTask: inserted asset not found")
	}

	n, err := av2.CountByTask(taskID, "")
	if err != nil {
		t.Fatal(err)
	}
	if n < 1 {
		t.Errorf("CountByTask: got %d, want >= 1", n)
	}
	if counts, err := av2.CountsByTypeForTask(taskID); err != nil {
		t.Fatal(err)
	} else if counts["root_domain"] < 1 {
		t.Errorf("CountsByTypeForTask: root_domain = %d, want >= 1", counts["root_domain"])
	}

	// offset past the end must return nothing, not fall back to page 1
	rest, err := av2.QueryByTask(taskID, "", 10, n)
	if err != nil {
		t.Fatal(err)
	}
	if len(rest) != 0 {
		t.Errorf("QueryByTask offset=%d: got %d rows, want 0", n, len(rest))
	}
}

// 任务资产列表按页取,不再被固定条数截断:60 条资产用 25/页要能完整翻出来。
func TestQueryByTaskPaging(t *testing.T) {
	d, av2, _ := testSetup(t)
	defer d.Close()

	const taskID = int64(99998)
	const n = 60
	for i := 0; i < n; i++ {
		id, err := av2.UpsertRootDomain(UpsertRootDomainReq{
			Domain: fmt.Sprintf("paging-%02d.querybytask.test", i),
			TaskID: taskID,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer deleteAsset(d, id)
	}

	total, err := av2.CountByTask(taskID, "root_domain")
	if err != nil {
		t.Fatal(err)
	}
	if total != n {
		t.Fatalf("CountByTask: got %d, want %d", total, n)
	}

	const size = 25
	seen := map[int64]bool{}
	for offset := 0; offset < total; offset += size {
		page, err := av2.QueryByTask(taskID, "root_domain", size, offset)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range page {
			if seen[a.ID] {
				t.Errorf("offset=%d: asset %d returned twice", offset, a.ID)
			}
			seen[a.ID] = true
		}
	}
	if len(seen) != n {
		t.Errorf("paged through %d assets, want %d", len(seen), n)
	}
}

func TestQueryByCompany(t *testing.T) {
	d, av2, cs := testSetup(t)
	defer d.Close()

	companyID, _, err := cs.UpsertCompany("QueryByCompanyCorp", "")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupCompany(d, companyID)

	cs.AddScope(companyID, []dto.ParsedScope{{Kind: "domain", Domain: "qbc-test.io", Raw: "qbc-test.io"}}, "test")

	id, err := av2.UpsertRootDomain(UpsertRootDomainReq{Domain: "qbc-test.io"})
	if err != nil {
		t.Fatal(err)
	}
	defer deleteAsset(d, id)

	if err := cs.RecomputeAttribution(); err != nil {
		t.Fatal(err)
	}

	assets, err := av2.QueryByCompany(companyID, "root_domain", 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range assets {
		if a.ID == id {
			found = true
		}
	}
	if !found {
		t.Error("QueryByCompany: attributed asset not found")
	}

	n, err := av2.CountByCompany(companyID, "root_domain")
	if err != nil {
		t.Fatal(err)
	}
	if n < 1 {
		t.Errorf("CountByCompany: got %d, want >= 1", n)
	}

	// offset past the end must return nothing, not fall back to page 1
	rest, err := av2.QueryByCompany(companyID, "root_domain", 10, n)
	if err != nil {
		t.Fatal(err)
	}
	if len(rest) != 0 {
		t.Errorf("QueryByCompany offset=%d: got %d rows, want 0", n, len(rest))
	}
}

// 企业资产列表同样按页取,不被固定条数截断。
func TestQueryByCompanyPaging(t *testing.T) {
	d, av2, cs := testSetup(t)
	defer d.Close()

	companyID, _, err := cs.UpsertCompany("QueryByCompanyPagingCorp", "")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupCompany(d, companyID)

	if added, _, errs := cs.AddScope(companyID, []dto.ParsedScope{{Kind: "domain", Domain: "qbc-paging.io", Raw: "qbc-paging.io"}}, "test"); added != 1 {
		t.Fatalf("AddScope: added=%d, errors=%v", added, errs)
	}

	// UpsertSubdomain 会顺带建根域名资产,一并清掉
	defer d.Exec(`DELETE FROM assets WHERE root_domain = 'qbc-paging.io'`)

	const n = 60
	for i := 0; i < n; i++ {
		if _, err := av2.UpsertSubdomain(UpsertSubdomainReq{
			Domain: fmt.Sprintf("paging-%02d.qbc-paging.io", i),
		}); err != nil {
			t.Fatal(err)
		}
	}

	total, err := av2.CountByCompany(companyID, "subdomain")
	if err != nil {
		t.Fatal(err)
	}
	if total != n {
		t.Fatalf("CountByCompany: got %d, want %d", total, n)
	}

	const size = 25
	seen := map[int64]bool{}
	for offset := 0; offset < total; offset += size {
		page, err := av2.QueryByCompany(companyID, "subdomain", size, offset)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range page {
			if seen[a.ID] {
				t.Errorf("offset=%d: asset %d returned twice", offset, a.ID)
			}
			seen[a.ID] = true
		}
	}
	if len(seen) != n {
		t.Errorf("paged through %d assets, want %d", len(seen), n)
	}
}

func TestCountsByType(t *testing.T) {
	d, av2, _ := testSetup(t)
	defer d.Close()

	id, err := av2.UpsertRootDomain(UpsertRootDomainReq{Domain: "counttest.example.biz"})
	if err != nil {
		t.Fatal(err)
	}
	defer deleteAsset(d, id)

	counts, err := av2.CountsByType()
	if err != nil {
		t.Fatal(err)
	}
	if counts["root_domain"] == 0 {
		t.Error("CountsByType: root_domain count should be > 0")
	}
}

// =====================================================================
// Company attribution at insert time
// =====================================================================

func TestCompanyAttributionAtInsertTime(t *testing.T) {
	d, av2, cs := testSetup(t)
	defer d.Close()

	companyID, _, err := cs.UpsertCompany("InsertAttrCorp", "")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupCompany(d, companyID)

	cs.AddScope(companyID, []dto.ParsedScope{{Kind: "domain", Domain: "insertattr.com", Raw: "insertattr.com"}}, "test")

	// Now insert a root domain — should be auto-attributed
	assetID, err := av2.UpsertRootDomain(UpsertRootDomainReq{Domain: "insertattr.com"})
	if err != nil {
		t.Fatal(err)
	}
	defer deleteAsset(d, assetID)

	var cid *int64
	d.QueryRow(`SELECT company_id FROM assets WHERE id = $1`, assetID).Scan(&cid)
	if cid == nil || *cid != companyID {
		t.Errorf("attribution at insert time: want company %d, got %v", companyID, cid)
	}
}

// =====================================================================
// calcCSegment
// =====================================================================

func TestCalcCSegment(t *testing.T) {
	tests := []struct {
		ip   string
		want string
	}{
		{"192.168.1.5", "192.168.1.0/24"},
		{"10.0.0.255", "10.0.0.0/24"},
		{"", ""},
		{"notanip", ""},
	}
	for _, tc := range tests {
		got := calcCSegment(tc.ip)
		if got != tc.want {
			t.Errorf("calcCSegment(%q): want %q, got %q", tc.ip, tc.want, got)
		}
	}
}

// =====================================================================
// normalizeURL
// =====================================================================

func TestNormalizeURL(t *testing.T) {
	tests := []struct {
		raw  string
		want string
	}{
		{"HTTPS://Example.COM/path", "https://example.com/path"},
		{"http://example.com/", "http://example.com"},
		{"http://example.com/page", "http://example.com/page"},
	}
	for _, tc := range tests {
		got := normalizeURL(tc.raw)
		if got != tc.want {
			t.Errorf("normalizeURL(%q): want %q, got %q", tc.raw, tc.want, got)
		}
	}
}

func TestAssetPaginationUsesStableIDTieBreaker(t *testing.T) {
	d, assets, _ := testSetup(t)
	defer d.Close()

	stamp := time.Now().UnixNano()
	taskID := stamp
	marker := fmt.Sprintf("stable-page-%d", stamp)
	sharedSeen := time.Date(2026, time.August, 21, 9, 0, 0, 0, time.UTC)
	ids := make([]int64, 0, 5)
	for i := 0; i < 5; i++ {
		var id int64
		domain := fmt.Sprintf("%s-%d.invalid", marker, i)
		if err := d.QueryRow(`INSERT INTO assets(type,domain,root_domain,task_ids,last_seen)
			VALUES ('root_domain',$1,$1,ARRAY[$2]::bigint[],$3) RETURNING id`,
			domain, taskID, sharedSeen).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	defer func() { _, _ = d.Exec(`DELETE FROM assets WHERE id=ANY($1::bigint[])`, ids) }()

	want := slices.Clone(ids)
	slices.Reverse(want)
	collect := func(query func(limit, offset int) ([]*Asset, error)) []int64 {
		t.Helper()
		var got []int64
		for offset := 0; offset < len(ids); offset += 2 {
			page, err := query(2, offset)
			if err != nil {
				t.Fatal(err)
			}
			for _, asset := range page {
				got = append(got, asset.ID)
			}
		}
		return got
	}
	if got := collect(func(limit, offset int) ([]*Asset, error) {
		return assets.QueryByTask(taskID, "root_domain", limit, offset)
	}); !slices.Equal(got, want) {
		t.Fatalf("task pagination order=%v want=%v", got, want)
	}
	if got := collect(func(limit, offset int) ([]*Asset, error) {
		return assets.QueryDSL(marker, "root_domain", 0, limit, offset)
	}); !slices.Equal(got, want) {
		t.Fatalf("DSL pagination order=%v want=%v", got, want)
	}
}

// TestAssetIPRejectsHostname pins the write-side guard added after a hostname in
// assets.ip broke company attribution: every asset type that persists an ip must
// refuse a non-address, and the message must tell the caller how to fix it.
func TestAssetIPRejectsHostname(t *testing.T) {
	d, av2, _ := testSetup(t)
	defer d.Close()

	hostname := "d63cd476.cdn.ucloud.com.cn"
	cases := []struct {
		name string
		call func() (int64, error)
	}{
		{"ip", func() (int64, error) {
			return av2.UpsertIP(UpsertIPReq{IP: hostname})
		}},
		{"http service", func() (int64, error) {
			return av2.UpsertHTTPService(UpsertHTTPServiceReq{URL: "https://example.com/", IP: hostname})
		}},
		{"other service", func() (int64, error) {
			return av2.UpsertOtherService(UpsertOtherServiceReq{IP: hostname, Port: 22, ServiceName: "ssh"})
		}},
		{"endpoint", func() (int64, error) {
			return av2.UpsertEndpoint(UpsertEndpointReq{URL: "https://example.com/a", Method: "GET", IP: hostname})
		}},
	}
	for _, tc := range cases {
		id, err := tc.call()
		if !errors.Is(err, ErrAssetIPInvalid) {
			deleteAsset(d, id)
			t.Fatalf("%s: err=%v, want %v", tc.name, err, ErrAssetIPInvalid)
		}
		// The caller has to learn the remedy, not just that something was wrong.
		if !strings.Contains(err.Error(), hostname) || !strings.Contains(err.Error(), "type=subdomain") {
			t.Fatalf("%s: message is not actionable: %v", tc.name, err)
		}
	}

	// An empty ip stays legal for the types where it is optional, and a real
	// address is still accepted.
	id, err := av2.UpsertHTTPService(UpsertHTTPServiceReq{URL: "https://ip-guard.example.com/"})
	if err != nil {
		t.Fatalf("empty ip rejected: %v", err)
	}
	deleteAsset(d, id)
	id, err = av2.UpsertIP(UpsertIPReq{IP: "203.0.113.7"})
	if err != nil {
		t.Fatalf("valid ip rejected: %v", err)
	}
	deleteAsset(d, id)
}

// TestQueryDSLInScopeMembership pins the agent-facing list_assets behavior: it
// returns assets that BELONG to the task's declared scope (membership, not literal
// value) — a root_domain scope surfaces its subdomains/services/endpoints even when
// those rows were produced by a different task — and honors ip/cidr scope for
// IP-literal hosts (the try_inet(domain) arm). Out-of-scope assets, including by id,
// are excluded. Direct source tasks' scope is included.
func TestQueryDSLInScopeMembership(t *testing.T) {
	d, assets, _ := testSetup(t)
	defer d.Close()

	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("scope membership", "goal", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	src, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("scope source", "goal", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(task.ID, false, false, false, nil)
		_, _ = NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(src.ID, false, false, false, nil)
	})
	// task ← src is a direct source relation.
	if _, err := d.Exec(`INSERT INTO task_relations(task_id, source_task_id) VALUES ($1,$2)`, task.ID, src.ID); err != nil {
		t.Fatal(err)
	}

	stamp := time.Now().UnixNano()
	root := fmt.Sprintf("sc%d.invalid", stamp)     // in-scope root domain (task)
	srcRoot := fmt.Sprintf("src%d.invalid", stamp) // in-scope via source task
	out := fmt.Sprintf("out%d.invalid", stamp)     // out of every scope
	marker := fmt.Sprintf("mk%d", stamp)           // bare-text token present in all rows
	foreignTask := stamp + 777                     // asset produced by an unrelated task

	// Scope: task owns root; source task owns srcRoot; task owns an IP /24.
	for _, sc := range []struct {
		tid  int64
		kind string
		dom  string
		net  string
	}{
		{task.ID, "root_domain", root, ""},
		{src.ID, "root_domain", srcRoot, ""},
		{task.ID, "ip", "", "198.51.100.0/24"},
	} {
		if _, err := NewTaskScopeStoreWithDB(d).Upsert(t.Context(), dto.TaskScope{TaskID: sc.tid, Kind: sc.kind, Domain: sc.dom, Net: sc.net}); err != nil {
			t.Fatalf("seed scope: %v", err)
		}
	}

	// Insert rows directly so root_domain/task_ids are controlled exactly. Every
	// in-scope row carries foreignTask in task_ids (never the current task) to prove
	// membership is by scope, not by producer.
	type row struct {
		typ, domain, rootDom, url, method, ip, title string
	}
	rows := []row{
		{"subdomain", "api." + root, root, "", "", "", marker},                        // under task root
		{"service", "www." + root, root, "https://www." + root + "/", "", "", marker}, // service under task root
		{"endpoint", "www." + root, root, "https://www." + root + "/a?" + marker + "=1", "GET", "", ""},
		{"subdomain", "dev." + srcRoot, srcRoot, "", "", "", marker},                                      // under source-task root
		{"endpoint", "198.51.100.9", "198.51.100.9", "http://198.51.100.9:8080/" + marker, "GET", "", ""}, // IP-literal host, ip col empty
		{"subdomain", "x." + out, out, "", "", "", marker},                                                // out of scope
	}
	var inScopeIDs, outIDs []int64
	for _, r := range rows {
		var id int64
		if err := d.QueryRow(`INSERT INTO assets(type,domain,root_domain,url,method,ip,page_title,task_ids,last_seen)
			VALUES ($1,NULLIF($2,''),NULLIF($3,''),NULLIF($4,''),NULLIF($5,''),NULLIF($6,''),NULLIF($7,''),ARRAY[$8]::bigint[],now())
			RETURNING id`,
			r.typ, r.domain, r.rootDom, r.url, r.method, r.ip, r.title, foreignTask).Scan(&id); err != nil {
			t.Fatalf("insert %s: %v", r.domain, err)
		}
		if r.rootDom == out {
			outIDs = append(outIDs, id)
		} else {
			inScopeIDs = append(inScopeIDs, id)
		}
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM assets WHERE id=ANY($1::bigint[]) OR id=ANY($2::bigint[])`, inScopeIDs, outIDs)
	})

	got, err := assets.QueryDSLInScope(marker, "", task.ID, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	gotIDs := map[int64]bool{}
	for _, a := range got {
		gotIDs[a.ID] = true
	}
	for _, id := range inScopeIDs {
		if !gotIDs[id] {
			t.Fatalf("in-scope asset %d missing from QueryDSLInScope result %v", id, gotIDs)
		}
	}
	for _, id := range outIDs {
		if gotIDs[id] {
			t.Fatalf("out-of-scope asset %d leaked into scoped query", id)
		}
	}

	// GetByIDsInScope: in-scope id returns, out-of-scope id is dropped.
	mixed := append(append([]int64{}, inScopeIDs[0]), outIDs[0])
	byID, err := assets.GetByIDsInScope(task.ID, mixed)
	if err != nil {
		t.Fatal(err)
	}
	if len(byID) != 1 || byID[0].ID != inScopeIDs[0] {
		t.Fatalf("GetByIDsInScope mixed ids → %+v, want only %d", byID, inScopeIDs[0])
	}

	// taskID<=0 (non-task context) falls back to global: the out-of-scope row is reachable.
	global, err := assets.QueryDSLInScope(marker, "", 0, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	var sawOut bool
	for _, a := range global {
		if a.ID == outIDs[0] {
			sawOut = true
		}
	}
	if !sawOut {
		t.Fatalf("taskID<=0 should fall back to global and include out-of-scope asset %d", outIDs[0])
	}
}

func TestAssetReadsBunOnly(t *testing.T) {
	d, _ := initTestDB(t)
	// The read path cannot fall back to database/sql.
	store := NewAssetStoreWithDB(&DB{Operator: d.Operator})
	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("read", "fixture", TaskCreateOptions{})
	require.NoError(t, err)
	company, err := NewCompanyStoreWithDB(d).UpsertByName("fixture")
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
	node, err := NewExplorationNodeStoreWithDB(d).AddNode(task.ExplorationID, KindFact, map[string]any{"summary": "fixture"}, 0, "confirmed", "worker", []int64{id})
	require.NoError(t, err)
	require.NoError(t, NewAssetStoreWithDB(d).SetTaskAssetSource(task.ID, id, "manual", "fixture", &node))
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
	meta, err := NewFindingStoreWithDB(d).FindingMetaByNodeID(task.ID)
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
	_, err = NewTaskScopeStoreWithDB(d).Upsert(t.Context(), dto.TaskScope{TaskID: task.ID, Kind: "root_domain", Domain: "own.example"})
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
	store := NewAssetStoreWithDB(&DB{Operator: Operator{Core: tx}})
	var id int64
	err = tx.QueryRow(`INSERT INTO assets(type,domain,root_domain,task_ids)
		VALUES ('root_domain','example.org','example.org',ARRAY[?]::bigint[]) RETURNING id`, task.ID).Scan(&id)
	require.NoError(t, err)
	_, err = NewTaskScopeStoreWithDB(&DB{Operator: Operator{Core: tx}}).Upsert(t.Context(), dto.TaskScope{TaskID: task.ID, Kind: "root_domain", Domain: "example.org"})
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
	counts, err = NewAssetStoreWithDB(d).CountsByType()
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
		_, err = NewTaskScopeStoreWithDB(d).Upsert(t.Context(), dto.TaskScope{TaskID: task.ID, Kind: "subdomain", Domain: domain})
		require.NoError(t, err)
		if root == "missing.example" {
			edges = append(edges, CoverageGraphEdge{Src: assetKey(child), Dst: "r:" + root})
			continue
		}
		company, err := NewCompanyStoreWithDB(d).UpsertByName(root)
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

func TestAssetWritesBunArraysAndConflicts(t *testing.T) {
	d, _ := initTestDB(t)
	// Exercise the production write path without a legacy SQL handle.
	s := NewAssetStoreWithDB(&DB{Operator: d.Operator})
	marker := `Owner's "?0" \ example, 你好`
	values := []string{marker, "NULL", "", "{a,b}"}
	auth := []map[string]any{{"type": "fixture", "description": marker}}
	req := UpsertHTTPServiceReq{URL: "https://app.example.org/", Technologies: values, Auth: auth, PageTitle: marker, TaskID: 1}
	id, err := s.UpsertHTTPService(req)
	require.NoError(t, err)
	req.TaskID = 2
	req.PageTitle = ""
	req.Technologies = []string{marker, "new"}
	again, err := s.UpsertHTTPService(req)
	require.NoError(t, err)
	require.Equal(t, id, again)
	rows, err := s.GetByIDs([]int64{id})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, marker, rows[0].PageTitle)
	require.ElementsMatch(t, append(values, "new"), rows[0].Technologies)
	require.ElementsMatch(t, []int64{1, 2}, rows[0].TaskIDs)
	require.Equal(t, auth, rows[0].Auth)
	ip, err := s.UpsertIP(UpsertIPReq{IP: "192.0.2.1"})
	require.NoError(t, err)
	rows, err = s.GetByIDs([]int64{ip})
	require.NoError(t, err)
	require.Equal(t, []string{}, rows[0].BoundDomains)
	require.Equal(t, []map[string]any{}, rows[0].OpenPorts)
	require.Equal(t, []int64{}, rows[0].TaskIDs)
	require.NoError(t, s.AppendIPBoundDomain("192.0.2.1", marker))
	require.NoError(t, s.AppendIPPort("192.0.2.1", 1234, marker))
	rows, err = s.GetByIDs([]int64{ip})
	require.NoError(t, err)
	require.Equal(t, []string{marker}, rows[0].BoundDomains)
	require.Equal(t, []map[string]any{{"port": float64(1234), "service": marker}}, rows[0].OpenPorts)
}

func TestAssetWritesRollbackDerivedRows(t *testing.T) {
	d, _ := initTestDB(t)
	s := NewAssetStoreWithDB(&DB{Operator: d.Operator})
	// The subdomain write follows both the root domain and the IP writes.
	_, err := s.UpsertSubdomain(UpsertSubdomainReq{
		Domain: "child.example.org", RecordType: "A", RecordValue: []string{"192.0.2.1", "bad\x00text"},
	})
	require.Error(t, err)
	counts, err := s.CountsByType()
	require.NoError(t, err)
	require.Empty(t, counts)
	_, err = s.UpsertApp(UpsertAppReq{Name: "app\x00"})
	require.Error(t, err)
	_, err = s.DeleteByHost("child.example.org\x00")
	require.Error(t, err)
	// The database rejects an invalid port after the transaction has begun.
	_, err = s.UpsertOtherService(UpsertOtherServiceReq{IP: "192.0.2.8", Port: 65536, ServiceName: "fixture"})
	require.Error(t, err)
	counts, err = s.CountsByType()
	require.NoError(t, err)
	require.Empty(t, counts)
}

func TestAssetWritesBorrowCallerTransaction(t *testing.T) {
	d, _ := initTestDB(t)
	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("writes", "fixture", TaskCreateOptions{})
	require.NoError(t, err)
	tx, err := d.Core.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer tx.Rollback()
	s := NewAssetStoreWithDB(&DB{Operator: Operator{Core: tx}})
	id, err := s.UpsertIP(UpsertIPReq{IP: "192.0.2.7"})
	require.NoError(t, err)
	require.NoError(t, s.AppendIPBoundDomain("192.0.2.7", "example.org"))
	require.NoError(t, s.AppendIPPort("192.0.2.7", 1234, "fixture"))
	m, err := s.AttachAssetsToTask(task.ID, []int64{id, id}, "manual fixture")
	require.NoError(t, err)
	require.Equal(t, TaskAssetMutation{Requested: 1, Attached: 1}, m)
	scope := dto.TaskScope{TaskID: task.ID, Kind: "root_domain", Domain: "example.org", Source: "manual", Reason: "fixture"}
	batch, err := s.RegisterTaskAssetScopes([]dto.TaskScope{scope, scope})
	require.NoError(t, err)
	require.Equal(t, dto.TaskAssetScopeMutation{Requested: 2, AssetsLinked: 1, AssetsExisting: 1, ScopesAdded: 1, ScopesExisting: 1}, batch)
	inside, err := s.QueryByTask(task.ID, "ip", 0, 0)
	require.NoError(t, err)
	require.Len(t, inside, 1)
	require.Equal(t, "manual fixture", inside[0].TaskSourceSummary)
	require.Len(t, inside[0].OpenPorts, 1)
	require.Equal(t, []string{"example.org"}, inside[0].BoundDomains)
	outside, err := NewAssetStoreWithDB(d).CountsByType()
	require.NoError(t, err)
	require.Empty(t, outside)
	detached, err := s.DetachAssetFromTask(task.ID, id)
	require.NoError(t, err)
	require.True(t, detached)
	require.NoError(t, tx.Rollback())
	scopes, err := NewTaskScopeStoreWithDB(d).List(t.Context(), task.ID)
	require.NoError(t, err)
	require.Empty(t, scopes)
	outside, err = NewAssetStoreWithDB(d).CountsByType()
	require.NoError(t, err)
	require.Empty(t, outside)
}

func TestAssetWritesAppOwnershipAndDeletion(t *testing.T) {
	d, _ := initTestDB(t)
	s := NewAssetStoreWithDB(&DB{Operator: d.Operator})
	companies := NewCompanyStoreWithDB(d)
	owner, err := companies.UpsertByName("owner")
	require.NoError(t, err)
	other, err := companies.UpsertByName("other")
	require.NoError(t, err)
	req := UpsertAppReq{Name: "first", BundleID: "org.example", CompanyID: &owner}
	id, err := s.UpsertApp(req)
	require.NoError(t, err)
	req.Name = "renamed"
	req.CompanyID = nil
	again, err := s.UpsertApp(req)
	require.NoError(t, err)
	require.Equal(t, id, again)
	rows, err := s.GetByIDs([]int64{id})
	require.NoError(t, err)
	require.Equal(t, &owner, rows[0].CompanyID)
	require.Equal(t, "renamed", rows[0].AppName)
	req.CompanyID = &other
	_, err = s.UpsertApp(req)
	require.NoError(t, err)
	deleted, err := s.DeleteByCompanyID(other)
	require.NoError(t, err)
	require.Equal(t, int64(1), deleted)
	_, err = s.UpsertSubdomain(UpsertSubdomainReq{Domain: "child.example.org"})
	require.NoError(t, err)
	counts, err := s.DeleteByHost(" Example.ORG. ")
	require.NoError(t, err)
	require.Equal(t, map[string]int64{"root_domain": 1, "subdomain": 1}, counts)
	counts, err = s.DeleteByHost("example.org")
	require.NoError(t, err)
	require.Empty(t, counts)
}

func TestAssetWritesTaskRuleOwnership(t *testing.T) {
	d, _ := initTestDB(t)
	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("rules", "fixture", TaskCreateOptions{})
	require.NoError(t, err)
	s := NewAssetStoreWithDB(&DB{Operator: d.Operator})
	rule, err := s.CreateTaskInterceptRule(task.ID, "", "exact_domain", "example.org", "owner's ?0", true)
	require.NoError(t, err)
	require.Equal(t, "block", rule.Action)
	require.Equal(t, "owner's ?0", rule.Note)
	_, err = s.UpdateTaskInterceptRule(task.ID+1, rule.ID, "block", rule.Kind, rule.Pattern, "wrong", false)
	require.ErrorIs(t, err, sql.ErrNoRows)
	updated, err := s.UpdateTaskInterceptRule(task.ID, rule.ID, "block", rule.Kind, rule.Pattern, "new", false)
	require.NoError(t, err)
	require.Equal(t, "new", updated.Note)
	require.False(t, updated.Enabled)
	require.NoError(t, s.ToggleTaskInterceptRule(task.ID, rule.ID, true))
	rules, err := s.ListTaskInterceptRules(task.ID)
	require.NoError(t, err)
	require.Len(t, rules, 1)
	require.True(t, rules[0].Enabled)
	deleted, err := s.DeleteTaskInterceptRule(task.ID+1, rule.ID)
	require.NoError(t, err)
	require.False(t, deleted)
	deleted, err = s.DeleteTaskInterceptRule(task.ID, rule.ID)
	require.NoError(t, err)
	require.True(t, deleted)
}
