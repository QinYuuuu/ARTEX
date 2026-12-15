package db_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestChatMentionStoreWithoutDatabase(t *testing.T) {
	_, err := db.NewChatMentionStoreWithDB(nil).Search(t.Context(), "", "", "")
	require.ErrorIs(t, err, db.ErrChatMentionUnavailable)
}

func TestChatMentionPagination(t *testing.T) {
	pg := tests.InitTestDB(t)
	store := db.NewChatMentionStoreWithDB(pg)
	findings := db.NewFindingStoreWithDB(pg)
	fid, err := findings.AddFinding(0, 0, "reference", "引用测试", "low", "summary", "proof", "test", nil)
	require.NoError(t, err)
	query := fmt.Sprintf("mention-pages-%d", fid)
	for i := 0; i < 43; i++ {
		id, err := findings.AddFinding(0, 0, "xss", query, "low", query, "proof", "test", nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = findings.DeleteFinding(id) })
	}
	var companyID, assetID int64
	if err := pg.BunDB.DB.QueryRow(`INSERT INTO companies(name,nkey) VALUES($1,$1) RETURNING id`, query).Scan(&companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pg.BunDB.DB.Exec(`DELETE FROM companies WHERE id=$1`, companyID) })
	if err := pg.BunDB.DB.QueryRow(`INSERT INTO assets(type,app_name,bundle_id) VALUES('app',$1,$1) RETURNING id`, query).Scan(&assetID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pg.BunDB.DB.Exec(`DELETE FROM assets WHERE id=$1`, assetID) })
	cursor := ""
	seen := map[string]bool{}
	for pageNum := 0; ; pageNum++ {
		if pageNum > 3 {
			t.Fatal("pagination did not terminate")
		}
		page, err := store.Search(t.Context(), "", query, cursor)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) > 20 {
			t.Fatal("page exceeded limit")
		}
		for _, item := range page.Items {
			key := fmt.Sprintf("%s:%d", item.Kind, item.ID)
			if seen[key] {
				t.Fatalf("duplicate %s", key)
			}
			seen[key] = true
		}
		if pageNum == 0 {
			if page.NextCursor == "" {
				t.Fatal("missing next page")
			}
			if _, err := store.Search(t.Context(), "", "changed", page.NextCursor); !errors.Is(err, db.ErrInvalidChatMentionCursor) {
				t.Fatalf("accepted stale cursor: %v", err)
			}
		}
		cursor = page.NextCursor
		if cursor == "" {
			break
		}
	}
	if len(seen) != 45 {
		t.Fatalf("lost records: %d", len(seen))
	}
	page, err := store.Search(t.Context(), "finding", fmt.Sprint(fid), "")
	if err != nil || len(page.Items) == 0 || page.Items[0].ID != fid {
		t.Fatalf("exact id not first: %+v %v", page, err)
	}
	next, err := store.Search(t.Context(), "finding", fmt.Sprint(fid), page.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range next.Items {
		if item.ID == fid {
			t.Fatal("exact id repeated on second page")
		}
	}
	if _, err := store.Search(t.Context(), "", "", "invalid"); !errors.Is(err, db.ErrInvalidChatMentionCursor) {
		t.Fatalf("bad cursor: %v", err)
	}
}

func TestChatMentionStoreCatalogAndRecords(t *testing.T) {
	pg := tests.InitTestDB(t)
	store := db.NewChatMentionStoreWithDB(pg)
	var cid int64
	require.NoError(t, pg.BunDB.DB.QueryRow(`INSERT INTO companies(name,nkey) VALUES('引用测试公司','mention-test-company') RETURNING id`).Scan(&cid))
	_, err := pg.BunDB.DB.Exec(`INSERT INTO company_scope(company_id,kind,domain,raw) VALUES($1,'domain','mention.example','mention.example')`, cid)
	require.NoError(t, err)
	companies := db.NewCompanyStoreWithDB(pg)
	company, err := companies.GetCompany(cid)
	require.NoError(t, err)
	require.Equal(t, "引用测试公司", company.Name)
	scope, err := companies.GetScope(cid)
	require.NoError(t, err)
	require.Len(t, scope, 1)
	require.Equal(t, "mention.example", scope[0].Domain)
	var assetIDs []int64
	for _, kind := range []string{"root_domain", "subdomain", "ip", "app", "service", "endpoint"} {
		var id int64
		require.NoError(t, pg.BunDB.DB.QueryRow(`INSERT INTO assets(type,company_id,domain,ip,app_name,url,method,extra)
          VALUES($1,$2,$3,'192.0.2.81','引用测试应用',$4,'GET','{"note":"参数和扩展信息"}') RETURNING id`,
			kind, cid, kind+".mention.example", "https://"+kind+".mention.example/path").Scan(&id))
		assetIDs = append(assetIDs, id)
		page, err := store.Search(t.Context(), kind, fmt.Sprint(id), "")
		require.NoError(t, err)
		require.NotEmpty(t, page.Items)
		require.Equal(t, id, page.Items[0].ID)
		require.Equal(t, kind, page.Items[0].Kind)
		if kind == "endpoint" {
			require.Equal(t, "GET https://endpoint.mention.example/path", page.Items[0].Label)
		}
		assets, err := db.NewAssetStoreWithDB(pg).GetByIDs([]int64{id})
		require.NoError(t, err)
		require.Len(t, assets, 1)
		require.Equal(t, kind, assets[0].Type)
		require.Equal(t, &cid, assets[0].CompanyID)
		require.Equal(t, "参数和扩展信息", assets[0].Extra["note"])
	}
	findingStore := db.NewFindingStoreWithDB(pg)
	fid, err := findingStore.AddFinding(0, 0, "reference", "引用测试", "low", "summary", "original proof", "test", assetIDs)
	require.NoError(t, err)
	_, err = pg.BunDB.DB.Exec(`UPDATE findings SET report='完整报告内容',summary='最新摘要' WHERE id=$1`, fid)
	require.NoError(t, err)
	finding, err := findingStore.GetFinding(fid)
	require.NoError(t, err)
	require.Equal(t, "完整报告内容", finding.Report)
	require.Equal(t, "最新摘要", finding.Summary)
	require.Equal(t, "original proof", finding.Evidence)
	require.ElementsMatch(t, assetIDs, finding.AssetIDs)
	finding, err = findingStore.GetFinding(9223372036854775807)
	require.NoError(t, err)
	require.Nil(t, finding)
	page, err := store.Search(t.Context(), "company", "%", "")
	require.NoError(t, err)
	require.Empty(t, page.Items)

	// Literal LIKE metacharacters and multibyte display limits survive the union.
	const literal = `a'b%_\c`
	name := literal + strings.Repeat("企", 160)
	nkey := strings.Repeat("名", 241)
	_, err = pg.BunDB.DB.Exec(`INSERT INTO companies(name,nkey) VALUES ($1,$2), ('a''bxxc','decoy')`, name, nkey)
	require.NoError(t, err)
	page, err = store.Search(t.Context(), "", literal, "")
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Equal(t, string([]rune(name)[:160]), page.Items[0].Label)
	require.Equal(t, strings.Repeat("名", 240), page.Items[0].Description)
	_, err = store.Search(t.Context(), "company", "\x00", "")
	require.ErrorContains(t, err, "22021")
}

func TestChatMentionCrossTableCursor(t *testing.T) {
	pg := tests.InitTestDB(t)
	store := db.NewChatMentionStoreWithDB(pg)
	ctx := t.Context()
	// 精确 ID 优先，随后 18 条文本匹配让第 20 条落在三个同 ID 结果之间。
	_, err := pg.BunDB.DB.Exec(`INSERT INTO companies(id,name,nkey) VALUES (42,'exact','exact'), (100,'item 42','company')`)
	require.NoError(t, err)
	_, err = pg.BunDB.DB.Exec(`INSERT INTO findings(id,name) SELECT n,'item 42' FROM generate_series(100,118) AS n`)
	require.NoError(t, err)
	_, err = pg.BunDB.DB.Exec(`INSERT INTO assets(id,type,app_name) VALUES (100,'app','item 42')`)
	require.NoError(t, err)

	first, err := store.Search(ctx, "", "42", "")
	require.NoError(t, err)
	require.Len(t, first.Items, 20)
	require.Equal(t, int64(42), first.Items[0].ID)
	require.Equal(t, "app", first.Items[19].Kind)
	require.Equal(t, int64(100), first.Items[19].ID)
	require.NotEmpty(t, first.NextCursor)
	_, err = store.Search(ctx, "asset", "42", first.NextCursor)
	require.ErrorIs(t, err, db.ErrInvalidChatMentionCursor)

	second, err := store.Search(ctx, "", "42", first.NextCursor)
	require.NoError(t, err)
	require.Empty(t, second.NextCursor)
	require.Len(t, second.Items, 2)
	require.Equal(t, "company", second.Items[0].Kind)
	require.Equal(t, "finding", second.Items[1].Kind)
	for _, item := range second.Items {
		require.Equal(t, int64(100), item.ID)
	}
	assets, err := store.Search(ctx, "asset", "", "")
	require.NoError(t, err)
	require.Equal(t, []db.ChatMention{first.Items[19]}, assets.Items)
}
