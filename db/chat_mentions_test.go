package db_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestChatMentionStoreWithoutDatabase(t *testing.T) {
	_, err := (*db.DB)(nil).ChatMentions().Search(t.Context(), "", "", "")
	require.ErrorIs(t, err, db.ErrChatMentionUnavailable)
}

func TestChatMentionPagination(t *testing.T) {
	pg := tests.InitTestDB(t)
	store := pg.ChatMentions()
	fid, err := pg.AddFinding(0, 0, "reference", "引用测试", "low", "summary", "proof", "test", nil)
	require.NoError(t, err)
	query := fmt.Sprintf("mention-pages-%d", fid)
	for i := 0; i < 43; i++ {
		id, err := pg.AddFinding(0, 0, "xss", query, "low", query, "proof", "test", nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pg.DeleteFinding(id) })
	}
	var companyID, assetID int64
	if err := pg.QueryRow(`INSERT INTO companies(name,nkey) VALUES($1,$1) RETURNING id`, query).Scan(&companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pg.Exec(`DELETE FROM companies WHERE id=$1`, companyID) })
	if err := pg.QueryRow(`INSERT INTO assets(type,app_name,bundle_id) VALUES('app',$1,$1) RETURNING id`, query).Scan(&assetID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pg.Exec(`DELETE FROM assets WHERE id=$1`, assetID) })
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
	store := pg.ChatMentions()
	var cid int64
	require.NoError(t, pg.QueryRow(`INSERT INTO companies(name,nkey) VALUES('引用测试公司','mention-test-company') RETURNING id`).Scan(&cid))
	_, err := pg.Exec(`INSERT INTO company_scope(company_id,kind,domain,raw) VALUES($1,'domain','mention.example','mention.example')`, cid)
	require.NoError(t, err)
	company, err := store.Company(cid)
	require.NoError(t, err)
	require.Equal(t, "引用测试公司", company.Name)
	scope, err := store.Scope(cid)
	require.NoError(t, err)
	require.Len(t, scope, 1)
	require.Equal(t, "mention.example", scope[0].Domain)
	var assetIDs []int64
	for _, kind := range []string{"root_domain", "subdomain", "ip", "app", "service", "endpoint"} {
		var id int64
		require.NoError(t, pg.QueryRow(`INSERT INTO assets(type,company_id,domain,ip,app_name,url,method,extra)
          VALUES($1,$2,$3,'192.0.2.81','引用测试应用',$4,'GET','{"note":"参数和扩展信息"}') RETURNING id`,
			kind, cid, kind+".mention.example", "https://"+kind+".mention.example/path").Scan(&id))
		assetIDs = append(assetIDs, id)
		page, err := store.Search(t.Context(), kind, fmt.Sprint(id), "")
		require.NoError(t, err)
		require.NotEmpty(t, page.Items)
		require.Equal(t, id, page.Items[0].ID)
		require.Equal(t, kind, page.Items[0].Kind)
		assets, err := store.Assets([]int64{id})
		require.NoError(t, err)
		require.Len(t, assets, 1)
		require.Equal(t, kind, assets[0].Type)
		require.Equal(t, &cid, assets[0].CompanyID)
		require.Equal(t, "参数和扩展信息", assets[0].Extra["note"])
	}
	fid, err := pg.AddFinding(0, 0, "reference", "引用测试", "low", "summary", "original proof", "test", assetIDs)
	require.NoError(t, err)
	_, err = pg.Exec(`UPDATE findings SET report='完整报告内容',summary='最新摘要' WHERE id=$1`, fid)
	require.NoError(t, err)
	finding, err := store.Finding(fid)
	require.NoError(t, err)
	require.Equal(t, "完整报告内容", finding.Report)
	require.Equal(t, "最新摘要", finding.Summary)
	require.Equal(t, "original proof", finding.Evidence)
	require.ElementsMatch(t, assetIDs, finding.AssetIDs)
	finding, err = store.Finding(9223372036854775807)
	require.NoError(t, err)
	require.Nil(t, finding)
	// Wildcards are literal input, rather than a whole-table match.
	page, err := store.Search(t.Context(), "company", "%", "")
	require.NoError(t, err)
	require.Empty(t, page.Items)
}
