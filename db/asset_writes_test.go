package db

import (
	"database/sql"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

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
	s := &assetStoreImpl{core: tx}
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
	outside, err := d.Assets().CountsByType()
	require.NoError(t, err)
	require.Empty(t, outside)
	detached, err := s.DetachAssetFromTask(task.ID, id)
	require.NoError(t, err)
	require.True(t, detached)
	require.NoError(t, tx.Rollback())
	scopes, err := d.Assets().TaskScopes().List(t.Context(), task.ID)
	require.NoError(t, err)
	require.Empty(t, scopes)
	outside, err = d.Assets().CountsByType()
	require.NoError(t, err)
	require.Empty(t, outside)
}

func TestAssetWritesAppOwnershipAndDeletion(t *testing.T) {
	d, _ := initTestDB(t)
	s := NewAssetStoreWithDB(&DB{Operator: d.Operator})
	owner, err := s.Companies().UpsertByName("owner")
	require.NoError(t, err)
	other, err := s.Companies().UpsertByName("other")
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
