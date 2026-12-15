package db

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReadStoresUseSharedDatabase(t *testing.T) {
	d, _ := initTestDB(t)
	t.Run("command history and totals", func(t *testing.T) {
		var eid int64
		require.NoError(t, d.BunDB.DB.QueryRow(`INSERT INTO explorations(goal) VALUES('history fixture') RETURNING id`).Scan(&eid))
		_, err := d.BunDB.DB.Exec(`INSERT INTO activity(exploration_id,kind,tool,tool_use_id,detail,is_error) VALUES
		($1,'tool_use','read','read-1','{"path":"example.txt"}',false),
		($1,'tool_result','read','read-1','not found',true),
		($1,'tool_use','list','list-1','{}',false)`, eid)
		require.NoError(t, err)
		store := NewActivityStoreWithDB(d)
		last, err := store.LastActivityAll()
		require.NoError(t, err)
		require.Positive(t, last[eid])
		rows, total, err := store.ListCommands(&eid, "read", -1, 0)
		require.NoError(t, err)
		require.Equal(t, 1, total)
		require.Len(t, rows, 1)
		require.Equal(t, eid, rows[0].ExpID)
		require.Equal(t, "not found", rows[0].Output)
		require.True(t, rows[0].IsError)
		stats, err := store.ToolStats(&eid, "read")
		require.NoError(t, err)
		require.Equal(t, []ToolStat{{Tool: "read", Total: 1, Errors: 1}}, stats)
		rows, total, err = store.ListCommands(&eid, "absent", 0, 50)
		require.NoError(t, err)
		require.Equal(t, []CommandRecord{}, rows)
		require.Zero(t, total)
	})
	t.Run("reference records", func(t *testing.T) {
		var cid, aid int64
		require.NoError(t, d.BunDB.DB.QueryRow(`INSERT INTO companies(name,nkey) VALUES('示例企业','mention-fixture') RETURNING id`).Scan(&cid))
		_, err := d.BunDB.DB.Exec(`INSERT INTO company_scope(company_id,kind,domain,raw) VALUES($1,'domain','example.test','example.test')`, cid)
		require.NoError(t, err)
		require.NoError(t, d.BunDB.DB.QueryRow(`INSERT INTO assets(type,company_id,ip) VALUES('ip',$1,'192.0.2.1') RETURNING id`, cid).Scan(&aid))
		fid, err := NewFindingStoreWithDB(d).AddFinding(0, 0, "fixture", "示例记录", "low", "摘要", "证据", "test", []int64{aid})
		require.NoError(t, err)
		findings := NewFindingStoreWithDB(d)
		companies := NewCompanyStoreWithDB(d)
		finding, err := findings.GetFinding(fid)
		require.NoError(t, err)
		require.Equal(t, "摘要", finding.Summary)
		assets, err := NewAssetStoreWithDB(d).GetByIDs(finding.AssetIDs)
		require.NoError(t, err)
		require.Len(t, assets, 1)
		require.Equal(t, aid, assets[0].ID)
		require.Equal(t, cid, *assets[0].CompanyID)
		company, err := companies.GetCompany(cid)
		require.NoError(t, err)
		require.Equal(t, "示例企业", company.Name)
		scope, err := companies.GetScope(cid)
		require.NoError(t, err)
		require.Len(t, scope, 1)
		require.Equal(t, "example.test", scope[0].Domain)
		missing, err := findings.GetFinding(9223372036854775807)
		require.NoError(t, err)
		require.Nil(t, missing)
	})
}
