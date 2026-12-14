package db

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

// cleanup helpers to remove test data
func cleanupCompany(d *DB, id int64) {
	d.Exec(`DELETE FROM company_scope WHERE company_id = $1`, id)
	d.Exec(`DELETE FROM companies WHERE id = $1`, id)
}

func TestCompanyUpsertAndGet(t *testing.T) {
	d, _ := initTestDB(t)
	cs := d.Companies()

	id, created, err := cs.UpsertCompany("Test Corp", "https://example.com/logo.png")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupCompany(d, id)
	if !created {
		t.Error("first upsert should report created=true")
	}

	// duplicate: same nkey, should not create new
	id2, created2, err := cs.UpsertCompany("Test Corp", "")
	if err != nil {
		t.Fatal(err)
	}
	if id2 != id {
		t.Errorf("dedup failed: %d != %d", id2, id)
	}
	if created2 {
		t.Error("second upsert should report created=false")
	}

	c, err := cs.GetCompany(id)
	if err != nil || c == nil {
		t.Fatalf("GetCompany: %v", err)
	}
	if c.Name != "Test Corp" {
		t.Errorf("name: %q", c.Name)
	}

	// GetCompanyByName
	c2, err := cs.GetCompanyByName("test corp") // normalised
	if err != nil || c2 == nil {
		t.Fatalf("GetCompanyByName: %v", err)
	}
	if c2.ID != id {
		t.Errorf("GetCompanyByName id mismatch: %d vs %d", c2.ID, id)
	}
}

func TestCreateCompanyWithScopeRejectsNormalizedDuplicate(t *testing.T) {
	d, _ := initTestDB(t)
	cs := d.Companies()

	stamp := time.Now().UnixNano()
	name := fmt.Sprintf("Strict Company %d", stamp)
	id, added, _, err := cs.CreateCompanyWithScope(name, "", []dto.ParsedScope{
		{Kind: "domain", Domain: fmt.Sprintf("strict-%d.example", stamp)},
	}, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupCompany(d, id)
	if added != 1 {
		t.Fatalf("initial scope: added=%d", added)
	}

	_, _, _, err = cs.CreateCompanyWithScope(
		"  "+strings.ToUpper(strings.ReplaceAll(name, " ", "   "))+"  ",
		"",
		[]dto.ParsedScope{{Kind: "domain", Domain: fmt.Sprintf("replacement-%d.example", stamp)}},
		"test",
	)
	if !errors.Is(err, ErrCompanyNameConflict) {
		t.Fatalf("duplicate create error=%v want ErrCompanyNameConflict", err)
	}
	scope, err := cs.GetScope(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(scope) != 1 || scope[0].Domain != fmt.Sprintf("strict-%d.example", stamp) {
		t.Fatalf("duplicate create changed existing scope: %+v", scope)
	}
}

func TestCreateCompanyWithScopeRollsBackOnScopeWriteFailure(t *testing.T) {
	d, _ := initTestDB(t)
	cs := d.Companies()

	name := fmt.Sprintf("Atomic Create %d", time.Now().UnixNano())
	_, _, _, err := cs.CreateCompanyWithScope(name, "", []dto.ParsedScope{
		{Kind: "keyword", Value: "invalid\x00postgres-text"},
	}, "test")
	if err == nil {
		t.Fatal("expected scope database write to fail")
	}
	company, getErr := cs.GetCompanyByName(name)
	if getErr != nil {
		t.Fatal(getErr)
	}
	if company != nil {
		defer cleanupCompany(d, company.ID)
		t.Fatalf("company row survived failed initial scope transaction: %+v", company)
	}
}

func TestCompanyScope(t *testing.T) {
	d, _ := initTestDB(t)
	cs := d.Companies()

	id, _, err := cs.UpsertCompany("ScopeTestCorp", "")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupCompany(d, id)

	lines := []dto.ParsedScope{{Kind: "domain", Domain: "example.com"}, {Kind: "cidr", Net: "192.168.1.0/24"}, {Kind: "ip", Net: "10.0.0.1/32"}}
	added, skipped, errs := cs.AddScope(id, lines, "test")
	if added != 3 {
		t.Errorf("want 3 added, got %d (errs: %v)", added, errs)
	}
	if skipped != 0 || errs != nil {
		t.Errorf("unexpected skipped=%d error=%v", skipped, errs)
	}

	// Adding again should skip (duplicate)
	added2, skipped2, err := cs.AddScope(id, lines, "test")
	if added2 != 0 || skipped2 != 3 || err != nil {
		t.Errorf("want 0 added 3 skipped, got %d added %d skipped err=%v", added2, skipped2, err)
	}

	scope, err := cs.GetScope(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(scope) != 3 {
		t.Errorf("want 3 scope rules, got %d", len(scope))
	}
}

func TestResolveCompany(t *testing.T) {
	d, _ := initTestDB(t)
	cs := d.Companies()

	id, _, err := cs.UpsertCompany("ResolveCorp", "")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupCompany(d, id)

	cs.AddScope(id, []dto.ParsedScope{{Kind: "domain", Domain: "resolve-test.io"}, {Kind: "cidr", Net: "10.20.0.0/16"}}, "test")

	// domain match
	cid, err := cs.ResolveCompany("resolve-test.io", "")
	if err != nil || cid == nil || *cid != id {
		t.Errorf("domain resolve: want %d, got %v (err %v)", id, cid, err)
	}

	// no match
	cid2, err := cs.ResolveCompany("notinscope.com", "")
	if err != nil || cid2 != nil {
		t.Errorf("no-match: want nil, got %v", cid2)
	}

	// IP/CIDR match
	cid3, err := cs.ResolveCompany("", "10.20.5.1")
	if err != nil || cid3 == nil || *cid3 != id {
		t.Errorf("cidr resolve: want %d, got %v (err %v)", id, cid3, err)
	}

	// IP outside CIDR
	cid4, err := cs.ResolveCompany("", "10.30.0.1")
	if err != nil || cid4 != nil {
		t.Errorf("cidr no-match: want nil, got %v", cid4)
	}
}

func TestUpdateScope(t *testing.T) {
	d, _ := initTestDB(t)
	cs := d.Companies()

	id, _, err := cs.UpsertCompany("UpdateScopeCorp", "")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupCompany(d, id)

	cs.AddScope(id, []dto.ParsedScope{{Kind: "domain", Domain: "old-domain.com", Raw: "old-domain.com"}}, "initial")

	// UpdateScope replaces
	added, errs := cs.ReplaceScope(id, []dto.ParsedScope{{Kind: "domain", Domain: "new-domain.com", Raw: "new-domain.com"}}, "replacement")
	if added != 1 || errs != nil {
		t.Errorf("ReplaceScope: added=%d err=%v", added, errs)
	}

	scope, _ := cs.GetScope(id)
	if len(scope) != 1 || scope[0].Domain != "new-domain.com" {
		t.Errorf("UpdateScope: expected new-domain.com only, got %+v", scope)
	}

}

func TestUpdateScopeRollsBackOnInsertFailure(t *testing.T) {
	d, _ := initTestDB(t)
	cs := d.Companies()

	name := fmt.Sprintf("Atomic Scope Update %d", time.Now().UnixNano())
	id, _, err := cs.UpsertCompany(name, "")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupCompany(d, id)
	oldDomain := fmt.Sprintf("old-%d.example", time.Now().UnixNano())
	added, _, addErrors := cs.AddScope(id, []dto.ParsedScope{{Kind: "domain", Domain: oldDomain}}, "initial")
	if added != 1 || addErrors != nil {
		t.Fatalf("seed scope: added=%d err=%v", added, addErrors)
	}

	added, updateErrors := cs.ReplaceScope(id, []dto.ParsedScope{
		{Kind: "keyword", Value: "invalid\x00postgres-text"},
	}, "replacement")
	if added != 0 || updateErrors == nil {
		t.Fatalf("failed update result: added=%d err=%v", added, updateErrors)
	}
	scope, err := cs.GetScope(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(scope) != 1 || scope[0].Domain != oldDomain {
		t.Fatalf("failed replacement did not preserve old scope: %+v", scope)
	}
}

func TestDeleteCompany(t *testing.T) {
	d, _ := initTestDB(t)
	cs := d.Companies()

	id, _, err := cs.UpsertCompany("DeleteMeCorp", "")
	if err != nil {
		t.Fatal(err)
	}
	cs.AddScope(id, []dto.ParsedScope{{Kind: "domain", Domain: "deletetest.com", Raw: "deletetest.com"}}, "test")

	if err := cs.DeleteCompany(id); err != nil {
		t.Fatal(err)
	}
	c, err := cs.GetCompany(id)
	if err != nil || c != nil {
		t.Error("expected company to be gone")
	}
	// scope should be cascade-deleted
	scope, _ := cs.GetScope(id)
	if len(scope) != 0 {
		t.Errorf("expected scope cascade-deleted, got %d rules", len(scope))
	}
}

func TestDeleteCompanyWithAssetsDeletesBoth(t *testing.T) {
	d, _ := initTestDB(t)
	cs := d.Companies()

	stamp := time.Now().UnixNano()
	id, _, err := cs.UpsertCompany(fmt.Sprintf("Delete Assets Company %d", stamp), "")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupCompany(d, id)
	var assetID int64
	domain := fmt.Sprintf("delete-assets-%d.example", stamp)
	if err := d.QueryRow(`
INSERT INTO assets(type, domain, root_domain, company_id, company_source)
VALUES ('root_domain', $1, $1, $2, 'explicit')
RETURNING id`, domain, id).Scan(&assetID); err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM assets WHERE id = $1`, assetID) //nolint:errcheck

	deleted, err := cs.DeleteCompanyWithAssets(id, true)
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 1 {
		t.Fatalf("assets deleted=%d want 1", deleted)
	}
	company, err := cs.GetCompany(id)
	if err != nil {
		t.Fatal(err)
	}
	if company != nil {
		t.Fatalf("company still exists: %+v", company)
	}
	var assetsRemaining int
	if err := d.QueryRow(`SELECT COUNT(*) FROM assets WHERE id = $1`, assetID).Scan(&assetsRemaining); err != nil {
		t.Fatal(err)
	}
	if assetsRemaining != 0 {
		t.Fatalf("asset %d survived company deletion", assetID)
	}
}

func TestRecomputeAttribution(t *testing.T) {
	d, _ := initTestDB(t)
	cs := d.Companies()
	as := d.Assets()

	id, _, err := cs.UpsertCompany("AttributeTestCorp", "")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupCompany(d, id)
	defer d.Exec(`DELETE FROM assets WHERE root_domain = 'attr-test.com'`)

	// insert asset before adding scope
	assetID, err := as.UpsertRootDomain(UpsertRootDomainReq{Domain: "attr-test.com"})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM assets WHERE id = $1`, assetID)

	// asset should not be attributed yet
	var companyID *int64
	d.QueryRow(`SELECT company_id FROM assets WHERE id = $1`, assetID).Scan(&companyID)
	if companyID != nil {
		t.Error("expected no company before scope added")
	}

	// add scope and recompute
	cs.AddScope(id, []dto.ParsedScope{{Kind: "domain", Domain: "attr-test.com", Raw: "attr-test.com"}}, "test")
	if err := cs.RecomputeAttribution(); err != nil {
		t.Fatal(err)
	}

	d.QueryRow(`SELECT company_id FROM assets WHERE id = $1`, assetID).Scan(&companyID)
	if companyID == nil || *companyID != id {
		t.Errorf("RecomputeAttribution: expected company %d, got %v", id, companyID)
	}
}

func TestListCompanies(t *testing.T) {
	d, _ := initTestDB(t)
	cs := d.Companies()

	id, _, err := cs.UpsertCompany("ListTestCorp", "")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupCompany(d, id)

	companies, err := cs.ListCompanies()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range companies {
		if c.ID == id {
			found = true
		}
	}
	if !found {
		t.Error("ListCompanies: created company not found")
	}
}

// companyTestSetup uses the same isolated PostgreSQL fixture as other stores.
func companyTestSetup(t *testing.T) (*DB, AssetStore, CompanyStore) {
	t.Helper()
	d, _ := initTestDB(t)
	return d, d.Assets(), d.Companies()
}

func TestCompanyStoreBunOnly(t *testing.T) {
	d, _ := initTestDB(t)
	// No legacy SQL handle or global pool is available to the store.
	store := NewCompanyStoreWithDB(&DB{Operator: d.Operator})
	companies, err := store.ListCompanies()
	require.NoError(t, err)
	require.Nil(t, companies)

	const name = "Zeta's ?0  Company"
	const logo = "https://example.org/logo?a=1&b=?1"
	const reason = "operator's ?1"
	rules := []dto.ParsedScope{
		{Kind: "keyword", Value: "zeta's ?0", Raw: "Zeta's ?0"},
		{Kind: "domain", Domain: "zeta.example", Raw: "ZETA.example"},
		{Kind: "ip", Net: "192.0.2.8/32", Raw: "192.0.2.8"},
	}
	id, added, skipped, err := store.CreateCompanyWithScope(name, logo, rules, reason)
	require.NoError(t, err)
	require.Equal(t, 3, added)
	require.Zero(t, skipped)
	same, created, err := store.UpsertCompany(name, "")
	require.NoError(t, err)
	require.Equal(t, id, same)
	require.False(t, created)
	company, err := store.GetCompanyByName(" ZETA's ?0 company ")
	require.NoError(t, err)
	require.NotNil(t, company)
	require.Equal(t, "zeta's ?0 company", company.NKey)
	require.Equal(t, name, company.Name)
	require.NotNil(t, company.Logo)
	require.Equal(t, logo, *company.Logo)
	var createdAt, updatedAt string
	require.NoError(t, d.QueryRow("SELECT created_at::text, updated_at::text FROM companies WHERE id=$1", id).Scan(&createdAt, &updatedAt))
	require.Equal(t, createdAt, company.CreatedAt)
	require.Equal(t, updatedAt, company.UpdatedAt)

	other, err := store.UpsertByName("Alpha")
	require.NoError(t, err)
	_, err = d.Exec("INSERT INTO assets(type, domain, company_id) VALUES ('root_domain', 'zeta.example', $1)", id)
	require.NoError(t, err)
	before := d.BunDB.DBStats().Queries
	companies, err = store.ListCompanies()
	require.Equal(t, uint32(2), d.BunDB.DBStats().Queries-before, "company list should batch scope reads")
	require.NoError(t, err)
	require.Len(t, companies, 2)
	require.Equal(t, other, companies[0].ID)
	require.Nil(t, companies[0].Logo)
	require.Equal(t, []ScopeRule{}, companies[0].Scope)
	require.Zero(t, companies[0].AssetCount)
	require.Equal(t, *company, companies[1].Company)
	require.Equal(t, 1, companies[1].AssetCount)
	scope, err := store.GetScope(id)
	require.NoError(t, err)
	require.Equal(t, scope, companies[1].Scope)
	require.Len(t, scope, len(rules))
	for i, rule := range scope {
		require.Equal(t, rules[i].Kind, rule.Kind)
		require.Equal(t, rules[i].Value, rule.Value)
		require.Equal(t, rules[i].Domain, rule.Domain)
		require.Equal(t, rules[i].Net, rule.Net)
		require.Equal(t, rules[i].Raw, rule.Raw)
		require.Equal(t, reason, rule.Reason)
	}
	added, skipped, err = store.AddScope(id, rules, "duplicate")
	require.NoError(t, err)
	require.Zero(t, added)
	require.Equal(t, len(rules), skipped)
	_, err = store.ReplaceScope(id, nil, "")
	require.NoError(t, err)
	scope, err = store.GetScope(id)
	require.NoError(t, err)
	require.Equal(t, []ScopeRule{}, scope)
	require.NoError(t, store.DeleteCompany(other))
}

func TestCompanyStoreRejectsNULWithoutChangingKeys(t *testing.T) {
	d, _ := initTestDB(t)
	store := d.Companies()
	id, _, err := store.UpsertCompany("Acme", "")
	require.NoError(t, err)
	_, _, err = store.UpsertCompany("Acme\x00", "new")
	require.Error(t, err)
	_, err = store.GetCompanyByName("Acme\x00")
	require.Error(t, err)
	company, err := store.GetCompany(id)
	require.NoError(t, err)
	require.Nil(t, company.Logo)
	rules := []dto.ParsedScope{
		{Kind: "domain", Domain: "acme.example"},
		{Kind: "keyword", Value: "acme", Raw: "acme\x00"},
	}
	added, skipped, err := store.AddScope(id, rules, "test")
	require.Error(t, err)
	require.Zero(t, added)
	require.Zero(t, skipped)
	scope, err := store.GetScope(id)
	require.NoError(t, err)
	require.Empty(t, scope)
	_, err = store.ResolveCompany("acme.example\x00", "")
	require.Error(t, err)
}

func TestCompanyLookupUsesAssetTransaction(t *testing.T) {
	d, _ := initTestDB(t)
	companyID, err := d.Companies().UpsertByName("Transaction")
	require.NoError(t, err)
	tx, err := d.Core.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer tx.Rollback()
	_, err = tx.Exec(`INSERT INTO company_scope(company_id, kind, value, raw)
		VALUES (?, 'icp', 'icp-1234', 'ICP-1234')`, companyID)
	require.NoError(t, err)
	store := &assetStoreImpl{core: tx}
	resolved, err := store.Companies().ResolveCompanyWithICP("missing.example", "192.0.2.1", "ICP-1234")
	require.NoError(t, err)
	require.Equal(t, &companyID, resolved)
	require.NoError(t, tx.Rollback())
	resolved, err = d.Companies().ResolveCompanyWithICP("", "", "ICP-1234")
	require.NoError(t, err)
	require.Nil(t, resolved)
}

func TestCompanyMalformedIPWarningSamples(t *testing.T) {
	d, _ := initTestDB(t)
	store := d.Companies()
	warning, err := store.MalformedIPAssetWarning()
	require.NoError(t, err)
	require.Empty(t, warning)
	_, err = d.Exec(`INSERT INTO assets(type, ip)
		SELECT 'ip', 'bad-' || i FROM generate_series(1, 6) AS i ORDER BY i`)
	require.NoError(t, err)
	require.NoError(t, store.RecomputeAttribution())
	warning, err = store.MalformedIPAssetWarning()
	require.NoError(t, err)
	require.Contains(t, warning, "6 条资产")
	require.Contains(t, warning, "bad-1")
	require.Contains(t, warning, "bad-5 等 6 条")
	require.NotContains(t, warning, "bad-6")
}

func TestCompanyAttributionPrecedenceAfterScopeRemoval(t *testing.T) {
	d, _ := initTestDB(t)
	store := d.Companies()
	// Insert the weaker matches first so a wrong company-ID tie break is visible.
	add := func(name string, rule dto.ParsedScope) int64 {
		t.Helper()
		id, _, _, err := store.CreateCompanyWithScope(name, "", []dto.ParsedScope{rule}, "")
		require.NoError(t, err)
		return id
	}
	icp := add("ICP", dto.ParsedScope{Kind: "icp", Value: "icp123"})
	network := add("Network", dto.ParsedScope{Kind: "cidr", Net: "192.0.2.0/24"})
	host := add("Host", dto.ParsedScope{Kind: "ip", Net: "192.0.2.8/32"})
	domain := add("Domain", dto.ParsedScope{Kind: "domain", Domain: "example.org"})
	var assetID int64
	err := d.QueryRow(`INSERT INTO assets(type, domain, root_domain, ip, icp)
		VALUES ('subdomain', 'api.example.org', 'example.org', '192.0.2.8', 'ICP 123') RETURNING id`).Scan(&assetID)
	require.NoError(t, err)
	require.NoError(t, store.RecomputeAttribution())
	for _, want := range []int64{domain, host, network, icp} {
		resolved, err := store.ResolveCompanyWithICP("example.org", "192.0.2.8", "ICP 123")
		require.NoError(t, err)
		require.Equal(t, &want, resolved)
		var owner *int64
		require.NoError(t, d.QueryRow("SELECT company_id FROM assets WHERE id=$1", assetID).Scan(&owner))
		require.Equal(t, &want, owner)
		_, err = store.ReplaceScope(want, nil, "")
		require.NoError(t, err)
	}
	var owner *int64
	require.NoError(t, d.QueryRow("SELECT company_id FROM assets WHERE id=$1", assetID).Scan(&owner))
	require.Nil(t, owner)
}
