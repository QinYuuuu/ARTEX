package db

import (
	"context"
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
	d.BunDB.DB.Exec(`DELETE FROM company_scope WHERE company_id = $1`, id)
	d.BunDB.DB.Exec(`DELETE FROM companies WHERE id = $1`, id)
}

func TestCompanyUpsertAndGet(t *testing.T) {
	d, _ := initTestDB(t)
	cs := NewCompanyStoreWithDB(d)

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
	cs := NewCompanyStoreWithDB(d)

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
	cs := NewCompanyStoreWithDB(d)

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
	cs := NewCompanyStoreWithDB(d)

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
	cs := NewCompanyStoreWithDB(d)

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
	cs := NewCompanyStoreWithDB(d)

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
	cs := NewCompanyStoreWithDB(d)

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
	cs := NewCompanyStoreWithDB(d)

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
	cs := NewCompanyStoreWithDB(d)

	stamp := time.Now().UnixNano()
	id, _, err := cs.UpsertCompany(fmt.Sprintf("Delete Assets Company %d", stamp), "")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupCompany(d, id)
	var assetID int64
	domain := fmt.Sprintf("delete-assets-%d.example", stamp)
	if err := d.BunDB.DB.QueryRow(`
INSERT INTO assets(type, domain, root_domain, company_id, company_source)
VALUES ('root_domain', $1, $1, $2, 'explicit')
RETURNING id`, domain, id).Scan(&assetID); err != nil {
		t.Fatal(err)
	}
	defer d.BunDB.DB.Exec(`DELETE FROM assets WHERE id = $1`, assetID) //nolint:errcheck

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
	if err := d.BunDB.DB.QueryRow(`SELECT COUNT(*) FROM assets WHERE id = $1`, assetID).Scan(&assetsRemaining); err != nil {
		t.Fatal(err)
	}
	if assetsRemaining != 0 {
		t.Fatalf("asset %d survived company deletion", assetID)
	}
}

func TestRecomputeAttribution(t *testing.T) {
	d, _ := initTestDB(t)
	cs := NewCompanyStoreWithDB(d)
	as := NewAssetStoreWithDB(d)

	id, _, err := cs.UpsertCompany("AttributeTestCorp", "")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupCompany(d, id)
	defer d.BunDB.DB.Exec(`DELETE FROM assets WHERE root_domain = 'attr-test.com'`)

	// insert asset before adding scope
	assetID, err := as.UpsertRootDomain(UpsertRootDomainReq{Domain: "attr-test.com"})
	if err != nil {
		t.Fatal(err)
	}
	defer d.BunDB.DB.Exec(`DELETE FROM assets WHERE id = $1`, assetID)

	// asset should not be attributed yet
	var companyID *int64
	d.BunDB.DB.QueryRow(`SELECT company_id FROM assets WHERE id = $1`, assetID).Scan(&companyID)
	if companyID != nil {
		t.Error("expected no company before scope added")
	}

	// add scope and recompute
	cs.AddScope(id, []dto.ParsedScope{{Kind: "domain", Domain: "attr-test.com", Raw: "attr-test.com"}}, "test")
	if err := cs.RecomputeAttribution(); err != nil {
		t.Fatal(err)
	}

	d.BunDB.DB.QueryRow(`SELECT company_id FROM assets WHERE id = $1`, assetID).Scan(&companyID)
	if companyID == nil || *companyID != id {
		t.Errorf("RecomputeAttribution: expected company %d, got %v", id, companyID)
	}
}

func TestListCompanies(t *testing.T) {
	d, _ := initTestDB(t)
	cs := NewCompanyStoreWithDB(d)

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
	return d, NewAssetStoreWithDB(d), NewCompanyStoreWithDB(d)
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
	require.NoError(t, d.BunDB.DB.QueryRow("SELECT created_at::text, updated_at::text FROM companies WHERE id=$1", id).Scan(&createdAt, &updatedAt))
	require.Equal(t, createdAt, company.CreatedAt)
	require.Equal(t, updatedAt, company.UpdatedAt)

	other, err := store.UpsertByName("Alpha")
	require.NoError(t, err)
	_, err = d.BunDB.DB.Exec("INSERT INTO assets(type, domain, company_id) VALUES ('root_domain', 'zeta.example', $1)", id)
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
	store := NewCompanyStoreWithDB(d)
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
	companies := NewCompanyStoreWithDB(d)
	companyID, err := companies.UpsertByName("Transaction")
	require.NoError(t, err)
	rollback := errors.New("rollback company and asset")
	assetStore := NewAssetStoreWithDB(d)
	err = d.RunInTx(t.Context(), func(ctx context.Context, op Operator) error {
		bound := &DB{Operator: op}
		require.NoError(t, bound.RunInTx(ctx, func(_ context.Context, nested Operator) error {
			require.True(t, op.Core == nested.Core, "a borrowed transaction must keep its executor")
			return nil
		}))
		added, _, err := NewCompanyStoreWithDB(bound).AddScope(companyID, []dto.ParsedScope{
			{Kind: "icp", Value: "icp-1234", Raw: "ICP-1234"},
		}, "test")
		require.NoError(t, err)
		require.Equal(t, 1, added)
		assets := NewAssetStoreWithDB(bound)
		id, err := assets.UpsertSubdomain(UpsertSubdomainReq{Domain: "app.example.org", ICP: "ICP-1234"})
		require.NoError(t, err)
		rows, err := assets.GetByIDs([]int64{id})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, &companyID, rows[0].CompanyID)
		outside, err := assetStore.CountsByType()
		require.NoError(t, err)
		require.Empty(t, outside, "the subdomain and its derived root must stay in the transaction")
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	outside, err := assetStore.CountsByType()
	require.NoError(t, err)
	require.Empty(t, outside)
	resolved, err := companies.ResolveCompanyWithICP("", "", "ICP-1234")
	require.NoError(t, err)
	require.Nil(t, resolved)
}

func TestCompanyMalformedIPWarningSamples(t *testing.T) {
	d, _ := initTestDB(t)
	store := NewCompanyStoreWithDB(d)
	warning, err := store.MalformedIPAssetWarning()
	require.NoError(t, err)
	require.Empty(t, warning)
	_, err = d.BunDB.DB.Exec(`INSERT INTO assets(type, ip)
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
	store := NewCompanyStoreWithDB(d)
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
	err := d.BunDB.DB.QueryRow(`INSERT INTO assets(type, domain, root_domain, ip, icp)
		VALUES ('subdomain', 'api.example.org', 'example.org', '192.0.2.8', 'ICP 123') RETURNING id`).Scan(&assetID)
	require.NoError(t, err)
	require.NoError(t, store.RecomputeAttribution())
	for _, want := range []int64{domain, host, network, icp} {
		resolved, err := store.ResolveCompanyWithICP("example.org", "192.0.2.8", "ICP 123")
		require.NoError(t, err)
		require.Equal(t, &want, resolved)
		var owner *int64
		require.NoError(t, d.BunDB.DB.QueryRow("SELECT company_id FROM assets WHERE id=$1", assetID).Scan(&owner))
		require.Equal(t, &want, owner)
		_, err = store.ReplaceScope(want, nil, "")
		require.NoError(t, err)
	}
	var owner *int64
	require.NoError(t, d.BunDB.DB.QueryRow("SELECT company_id FROM assets WHERE id=$1", assetID).Scan(&owner))
	require.Nil(t, owner)
}

func TestExplicitCompanyAttributionSurvivesScopeRebuild(t *testing.T) {
	d, as, cs := companyTestSetup(t)

	stamp := time.Now().UnixNano()
	explicitCompany, _, err := cs.UpsertCompany(fmt.Sprintf("Explicit Attribution %d", stamp), "")
	if err != nil {
		t.Fatal(err)
	}
	autoCompany, _, err := cs.UpsertCompany(fmt.Sprintf("Automatic Attribution %d", stamp), "")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupCompany(d, explicitCompany)
	defer cleanupCompany(d, autoCompany)

	domain := fmt.Sprintf("explicit-%d.invalid", stamp)
	icp := fmt.Sprintf("ICP-%d", stamp)
	network := fmt.Sprintf("2001:db8:%x::/64", uint64(stamp)&0xffff)
	ip := fmt.Sprintf("2001:db8:%x::10", uint64(stamp)&0xffff)

	// A pre-existing row with company_id and no provenance value represents old
	// installations. The schema default conservatively treats it as explicit.
	var assetID int64
	if err := d.BunDB.DB.QueryRow(`INSERT INTO assets(type,domain,root_domain,company_id)
		VALUES ('root_domain',$1,$1,$2) RETURNING id`, domain, explicitCompany).Scan(&assetID); err != nil {
		t.Fatal(err)
	}
	defer deleteAsset(d, assetID)
	appID, err := as.UpsertApp(UpsertAppReq{
		Name: fmt.Sprintf("explicit-app-%d", stamp), ICP: icp, CompanyID: &explicitCompany,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer deleteAsset(d, appID)
	autoAssetID, err := as.UpsertIP(UpsertIPReq{IP: ip})
	if err != nil {
		t.Fatal(err)
	}
	defer deleteAsset(d, autoAssetID)

	rules := []dto.ParsedScope{
		{Kind: "domain", Domain: domain},
		{Kind: "icp", Value: NormalizeICP(icp), Raw: icp},
		{Kind: "cidr", Net: network},
	}
	if added, _, writeErr := cs.AddScope(autoCompany, rules, "test"); added != len(rules) || writeErr != nil {
		t.Fatalf("AddScope: added=%d err=%v", added, writeErr)
	}

	assertCompany := func(id, want int64, source string) {
		t.Helper()
		var got *int64
		var gotSource string
		if err := d.BunDB.DB.QueryRow(`SELECT company_id,company_source FROM assets WHERE id=$1`, id).Scan(&got, &gotSource); err != nil {
			t.Fatal(err)
		}
		if got == nil || *got != want || gotSource != source {
			t.Fatalf("asset %d company=%v source=%q, want %d/%q", id, got, gotSource, want, source)
		}
	}
	assertCompany(assetID, explicitCompany, "explicit")
	assertCompany(appID, explicitCompany, "explicit")
	assertCompany(autoAssetID, autoCompany, "scope")

	// Replacing every matching rule detaches only the automatically-owned row.
	if _, writeErr := cs.ReplaceScope(autoCompany, []dto.ParsedScope{
		{Kind: "domain", Domain: fmt.Sprintf("replacement-%d.invalid", stamp)},
	}, "test"); writeErr != nil {
		t.Fatalf("ReplaceScope: err=%v", writeErr)
	}
	assertCompany(assetID, explicitCompany, "explicit")
	assertCompany(appID, explicitCompany, "explicit")
	var autoCompanyID *int64
	var autoSource string
	if err := d.BunDB.DB.QueryRow(`SELECT company_id,company_source FROM assets WHERE id=$1`, autoAssetID).Scan(&autoCompanyID, &autoSource); err != nil {
		t.Fatal(err)
	}
	if autoCompanyID != nil || autoSource != "scope" {
		t.Fatalf("automatic asset was not detached: company=%v source=%q", autoCompanyID, autoSource)
	}

	if err := cs.RecomputeAttribution(); err != nil {
		t.Fatal(err)
	}
	assertCompany(assetID, explicitCompany, "explicit")
	assertCompany(appID, explicitCompany, "explicit")

	// Deleting the explicitly selected company detaches through the FK, then the
	// transactional rebuild may adopt the assets into a still-valid scope.
	if _, writeErr := cs.ReplaceScope(autoCompany, []dto.ParsedScope{
		{Kind: "domain", Domain: domain},
		{Kind: "icp", Value: NormalizeICP(icp), Raw: icp},
	}, "test"); writeErr != nil {
		t.Fatalf("restore fallback scope: err=%v", writeErr)
	}
	if err := cs.DeleteCompany(explicitCompany); err != nil {
		t.Fatal(err)
	}
	assertCompany(assetID, autoCompany, "scope")
	assertCompany(appID, autoCompany, "scope")
}

func TestCompanyICPAttribution(t *testing.T) {
	d, _ := initTestDB(t)
	// 关连接必须走 t.Cleanup 且**注册在清理之前**：t.Cleanup 是后进先出，
	// 先注册关闭 → 关闭最后执行，下面的数据清理才连得上库。
	// 原先这里是 `defer d.Close()`：defer 在函数返回时先跑，t.Cleanup 在那之后
	// 才执行，于是清理语句全落在**已关闭的连接**上、错误又被 `_, _ =` 丢弃，
	// 资产与公司就永久残留在库里。残留本身不会立刻报错，但本用例用
	// `MAX(companies.id)+1` 当假 TaskID 给资产打标（见下方 suffix），
	// 一旦这个数字与别的用例的任务 id 撞上，那个用例按「恰好 N 个资产」的断言
	// 就会莫名失败——排查成本极高。
	t.Cleanup(func() { d.Close() })

	var suffix int64
	if err := d.BunDB.DB.QueryRow(`SELECT COALESCE(MAX(id),0)+1 FROM companies`).Scan(&suffix); err != nil {
		t.Fatal(err)
	}
	cs := NewCompanyStoreWithDB(d)
	as := NewAssetStoreWithDB(d)
	companyID, _, err := cs.UpsertCompany(fmt.Sprintf("ICP Scope Co %d", suffix), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// 不吞错误：清理失败会污染后续用例，必须让它在本次运行里显形。
		if _, err := d.BunDB.DB.Exec(`DELETE FROM assets WHERE task_ids @> ARRAY[$1]::bigint[]`, suffix); err != nil {
			t.Errorf("清理测试资产失败: %v", err)
		}
		if _, err := d.BunDB.DB.Exec(`DELETE FROM companies WHERE id=$1`, companyID); err != nil {
			t.Errorf("清理测试公司失败: %v", err)
		}
	})

	// A keyword can guide an Agent, but must never claim an asset by its name.
	added, _, writeErr := cs.AddScope(companyID, []dto.ParsedScope{
		{Kind: "icp", Value: "京icp备998877号", Raw: "京 ICP备 998877号"},
		{Kind: "keyword", Value: "icp scope", Raw: "ICP Scope"},
	}, "unit test")
	if added != 2 || writeErr != nil {
		t.Fatalf("add structured scope: added=%d err=%v", added, writeErr)
	}

	rootID, err := as.UpsertRootDomain(UpsertRootDomainReq{
		Domain: fmt.Sprintf("icp-scope-%d.example", suffix), ICP: "京icp备998877号", TaskID: suffix,
	})
	if err != nil {
		t.Fatal(err)
	}
	appID, err := as.UpsertApp(UpsertAppReq{
		Name: fmt.Sprintf("ICP Scope Keyword Only %d", suffix), TaskID: suffix,
	})
	if err != nil {
		t.Fatal(err)
	}
	icpAppID, err := as.UpsertApp(UpsertAppReq{
		Name: fmt.Sprintf("ICP Matched App %d", suffix), ICP: " 京 ICP备 998877号 ", TaskID: suffix,
	})
	if err != nil {
		t.Fatal(err)
	}

	assertCompany := func(assetID int64, want *int64) {
		t.Helper()
		var got *int64
		if err := d.BunDB.DB.QueryRow(`SELECT company_id FROM assets WHERE id=$1`, assetID).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if want == nil && got != nil {
			t.Fatalf("asset %d attributed by keyword: %d", assetID, *got)
		}
		if want != nil && (got == nil || *got != *want) {
			t.Fatalf("asset %d company=%v want %d", assetID, got, *want)
		}
	}
	assertCompany(rootID, &companyID)
	assertCompany(appID, nil)
	assertCompany(icpAppID, &companyID)
}

// TestCompanyScopeAttribution exercises the full loop against isolated PostgreSQL: create
// company (unique name), add scope, and verify auto-attribution at insert time,
// backfill of a pre-existing asset, CIDR + domain-suffix matching, and that
// out-of-scope assets stay unattributed.
func TestCompanyScopeAttribution(t *testing.T) {
	d, _ := initTestDB(t)
	as := NewAssetStoreWithDB(d)
	cs := NewCompanyStoreWithDB(d)

	var startMax int64
	if err := d.BunDB.DB.QueryRow(`SELECT COALESCE(MAX(id),0) FROM assets`).Scan(&startMax); err != nil {
		d.Close()
		t.Fatalf("startMax: %v", err)
	}
	t.Cleanup(func() {
		_, _ = d.BunDB.DB.Exec(`DELETE FROM assets WHERE id > $1`, startMax)
		d.Close()
	})

	uniq := startMax + 1
	root := fmt.Sprintf("scopetest%d.com", uniq)
	sub := "api." + root
	ipIn := "198.51.100.9"
	ipOut := "203.0.113.9"
	outDomain := fmt.Sprintf("other%d.net", uniq)

	cid, _, err := cs.UpsertCompany(fmt.Sprintf("ScopeCo %d", uniq), "")
	if err != nil {
		t.Fatalf("UpsertCompany: %v", err)
	}

	// a pre-existing asset (inserted BEFORE any scope) — must be back-filled.
	preID, err := as.UpsertSubdomain(UpsertSubdomainReq{Domain: sub})
	if err != nil {
		t.Fatalf("pre upsert: %v", err)
	}
	var preCompanyID *int64
	d.BunDB.DB.QueryRow(`SELECT company_id FROM assets WHERE id = $1`, preID).Scan(&preCompanyID)
	if preCompanyID != nil {
		t.Fatalf("pre-scope asset should be unattributed, got %v", *preCompanyID)
	}

	cs.AddScope(cid, []dto.ParsedScope{{Kind: "domain", Domain: root}, {Kind: "cidr", Net: "198.51.100.0/24"}}, "unit test")

	mustCid := func(id int64, want int64, label string) {
		var cID *int64
		d.BunDB.DB.QueryRow(`SELECT company_id FROM assets WHERE id = $1`, id).Scan(&cID)
		if cID == nil {
			t.Fatalf("%s company_id = nil, want %d", label, want)
		}
		if *cID != want {
			t.Fatalf("%s company_id = %d, want %d", label, *cID, want)
		}
	}
	mustNil := func(id int64, label string) {
		var cID *int64
		d.BunDB.DB.QueryRow(`SELECT company_id FROM assets WHERE id = $1`, id).Scan(&cID)
		if cID != nil {
			t.Fatalf("%s should be unattributed, got %d", label, *cID)
		}
	}

	// backfill attributed the pre-existing subdomain (domain suffix match).
	mustCid(preID, cid, "pre-existing subdomain (backfill)")

	// insert-time attribution: ip in CIDR, another subdomain.
	ipInID, err := as.UpsertIP(UpsertIPReq{IP: ipIn})
	if err != nil {
		t.Fatalf("UpsertIP in: %v", err)
	}
	mustCid(ipInID, cid, "in-CIDR ip (insert-time)")

	sub2ID, err := as.UpsertSubdomain(UpsertSubdomainReq{Domain: "www." + root})
	if err != nil {
		t.Fatalf("UpsertSubdomain: %v", err)
	}
	mustCid(sub2ID, cid, "new subdomain (insert-time)")

	// out of scope stays unattributed.
	outID, err := as.UpsertRootDomain(UpsertRootDomainReq{Domain: outDomain})
	if err != nil {
		t.Fatalf("UpsertRootDomain out: %v", err)
	}
	mustNil(outID, "out-of-scope domain")

	ipOutID, err := as.UpsertIP(UpsertIPReq{IP: ipOut})
	if err != nil {
		t.Fatalf("UpsertIP out: %v", err)
	}
	mustNil(ipOutID, "out-of-CIDR ip")
}

func TestAssetUpsertWaitsForCompanyScopeMutation(t *testing.T) {
	d, assets, companies := companyTestSetup(t)

	stamp := time.Now().UnixNano()
	domain := fmt.Sprintf("scope-lock-%d.example", stamp)
	oldCompany, _, err := companies.UpsertCompany(fmt.Sprintf("Scope Lock Old %d", stamp), "")
	if err != nil {
		t.Fatal(err)
	}
	newCompany, _, err := companies.UpsertCompany(fmt.Sprintf("Scope Lock New %d", stamp), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.BunDB.DB.Exec(`DELETE FROM assets WHERE domain = $1`, domain)
		_, _ = d.BunDB.DB.Exec(`DELETE FROM companies WHERE id IN ($1,$2)`, oldCompany, newCompany)
	})
	if added, _, err := companies.AddScope(oldCompany, []dto.ParsedScope{
		{Kind: "domain", Domain: domain},
	}, "test"); err != nil || added != 1 {
		t.Fatalf("seed old scope: added=%d err=%v", added, err)
	}

	mutation, err := d.Core.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mutation.Rollback() //nolint:errcheck
	if err := lockCompanyScopeMutation(t.Context(), mutation); err != nil {
		t.Fatal(err)
	}
	if _, err := mutation.NewDelete().Table("company_scope").
		Where("company_id = ? AND kind = 'domain' AND domain = ?", oldCompany, domain).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := insertScopeRuleTx(t.Context(), mutation, newCompany, dto.ParsedScope{
		Kind: "domain", Domain: domain, Raw: domain,
	}, "test"); err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	type result struct {
		id  int64
		err error
	}
	resultCh := make(chan result, 1)
	go func() {
		close(started)
		id, err := assets.UpsertRootDomain(UpsertRootDomainReq{Domain: domain})
		resultCh <- result{id: id, err: err}
	}()
	<-started
	select {
	case got := <-resultCh:
		t.Fatalf("asset upsert escaped scope mutation lock: %+v", got)
	case <-time.After(100 * time.Millisecond):
	}

	if err := mutation.Commit(); err != nil {
		t.Fatal(err)
	}
	var got result
	select {
	case got = <-resultCh:
	case <-time.After(3 * time.Second):
		t.Fatal("asset upsert did not resume after scope mutation committed")
	}
	if got.err != nil {
		t.Fatal(got.err)
	}
	var companyID *int64
	if err := d.BunDB.DB.QueryRow(`SELECT company_id FROM assets WHERE id=$1`, got.id).Scan(&companyID); err != nil {
		t.Fatal(err)
	}
	if companyID == nil || *companyID != newCompany {
		t.Fatalf("asset retained stale company: got=%v want=%d", companyID, newCompany)
	}
}

func TestResolveAndRecomputeUseStableCompanyIDTieBreak(t *testing.T) {
	d, assets, companies := companyTestSetup(t)

	stamp := time.Now().UnixNano()
	first, _, err := companies.UpsertCompany(fmt.Sprintf("Tie Break First %d", stamp), "")
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := companies.UpsertCompany(fmt.Sprintf("Tie Break Second %d", stamp), "")
	if err != nil {
		t.Fatal(err)
	}
	want := min(first, second)
	domain := fmt.Sprintf("tie-break-%d.example", stamp)
	segment := uint64(stamp) & 0xffff
	network := fmt.Sprintf("2001:db8:%x:1::/64", segment)
	ip := fmt.Sprintf("2001:db8:%x:1::42", segment)
	icp := fmt.Sprintf("ICP-TIE-%d", stamp)
	appName := fmt.Sprintf("Tie Break App %d", stamp)
	t.Cleanup(func() {
		_, _ = d.BunDB.DB.Exec(`DELETE FROM assets WHERE domain=$1 OR ip=$2 OR app_name=$3`, domain, ip, appName)
		_, _ = d.BunDB.DB.Exec(`DELETE FROM companies WHERE id IN ($1,$2)`, first, second)
	})

	rules := []dto.ParsedScope{
		{Kind: "domain", Domain: domain},
		{Kind: "cidr", Net: network},
		{Kind: "icp", Value: NormalizeICP(icp), Raw: icp},
	}
	for _, companyID := range []int64{second, first} {
		if added, _, err := companies.AddScope(companyID, rules, "test"); err != nil || added != len(rules) {
			t.Fatalf("add company %d rules: added=%d err=%v", companyID, added, err)
		}
	}

	assertResolved := func(label string, got *int64, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s resolve: %v", label, err)
		}
		if got == nil || *got != want {
			t.Fatalf("%s resolve=%v want lowest company id %d", label, got, want)
		}
	}
	got, err := companies.ResolveCompany(domain, "")
	assertResolved("domain", got, err)
	got, err = companies.ResolveCompany("", ip)
	assertResolved("network", got, err)
	got, err = companies.ResolveCompanyWithICP("", "", icp)
	assertResolved("icp", got, err)

	rootID, err := assets.UpsertRootDomain(UpsertRootDomainReq{Domain: domain})
	if err != nil {
		t.Fatal(err)
	}
	ipID, err := assets.UpsertIP(UpsertIPReq{IP: ip})
	if err != nil {
		t.Fatal(err)
	}
	appID, err := assets.UpsertApp(UpsertAppReq{Name: appName, ICP: icp})
	if err != nil {
		t.Fatal(err)
	}
	assertAssets := func(stage string) {
		t.Helper()
		for _, id := range []int64{rootID, ipID, appID} {
			var got *int64
			if err := d.BunDB.DB.QueryRow(`SELECT company_id FROM assets WHERE id=$1`, id).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got == nil || *got != want {
				t.Fatalf("%s asset %d company=%v want=%d", stage, id, got, want)
			}
		}
	}
	assertAssets("live")
	if err := companies.RecomputeAttribution(); err != nil {
		t.Fatal(err)
	}
	assertAssets("recomputed")
}

func TestCompanyScopeLimitsAndCheckedErrors(t *testing.T) {
	d, _, companies := companyTestSetup(t)
	stamp := time.Now().UnixNano()
	companyID, _, err := companies.UpsertCompany(fmt.Sprintf("Scope Limits %d", stamp), "")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupCompany(d, companyID)
	// 曾经封顶 256 条,逐个 IP / 域名录范围的企业很容易撞上;现在不限条数。
	const bulk = 300
	rules := make([]dto.ParsedScope, bulk)
	for i := range rules {
		rules[i] = dto.ParsedScope{Kind: "keyword", Value: fmt.Sprintf("limit-%d-%d", stamp, i)}
	}
	if added, _, err := companies.AddScope(companyID, rules, "test"); err != nil || added != bulk {
		t.Fatalf("bulk scope insert: added=%d want=%d err=%v", added, bulk, err)
	}
	if added, _, err := companies.AddScope(companyID, []dto.ParsedScope{
		{Kind: "keyword", Value: fmt.Sprintf("limit-%d-extra", stamp)},
	}, "test"); added != 1 || err != nil {
		t.Fatalf("append past the old cap: added=%d err=%v", added, err)
	}
	var count int
	if err := d.BunDB.DB.QueryRow(`SELECT count(*) FROM company_scope WHERE company_id=$1`, companyID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != bulk+1 {
		t.Fatalf("scope count=%d want=%d", count, bulk+1)
	}

	missingID := companyID + 1_000_000_000
	if _, _, err := companies.AddScope(missingID, nil, "test"); !errors.Is(err, ErrCompanyNotFound) {
		t.Fatalf("missing add error=%v want ErrCompanyNotFound", err)
	}
	if _, err := companies.ReplaceScope(missingID, nil, "test"); !errors.Is(err, ErrCompanyNotFound) {
		t.Fatalf("missing update error=%v want ErrCompanyNotFound", err)
	}
	if _, err := companies.DeleteCompanyWithAssets(missingID, true); !errors.Is(err, ErrCompanyNotFound) {
		t.Fatalf("missing delete error=%v want ErrCompanyNotFound", err)
	}
}

func TestCompanyScopeCheckedReturnsSystemErrorSeparately(t *testing.T) {
	d, _ := initTestDB(t)
	companies := NewCompanyStoreWithDB(d)
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	_, _, err := companies.AddScope(1, nil, "test")
	if err == nil {
		t.Fatal("closed database did not return a system error")
	}
	if errors.Is(err, ErrCompanyNotFound) {
		t.Fatalf("system error misclassified: %v", err)
	}
}

func TestCompanyScopeMutationLockDoesNotReuseInfrastructureLocks(t *testing.T) {
	reserved := map[string]int64{
		"schema migration":         7337741001,
		"cross-package test suite": 7337741002,
	}
	for name, key := range reserved {
		if companyScopeMutationLock == key {
			t.Fatalf("company scope mutation lock reuses the %s advisory lock key %d", name, key)
		}
	}
}
