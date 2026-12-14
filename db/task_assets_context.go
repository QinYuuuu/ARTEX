package db

import (
	"context"
	"net/url"
	"sort"
	"strings"

	"github.com/uptrace/bun"
)

// Only direct, live sources participate. Never follow source chains recursively.
func (s *assetStoreImpl) directTaskContext(taskID int64) *bun.SelectQuery {
	current := s.core.NewSelect().Table("tasks").
		ColumnExpr("id AS task_id, exploration_id, false AS inherited").
		Where("id = ? AND deleted_at IS NULL", taskID)
	sources := s.core.NewSelect().TableExpr("task_relations AS relation").
		ColumnExpr("source.id, source.exploration_id, true").
		Join("JOIN tasks AS source ON source.id=relation.source_task_id AND source.deleted_at IS NULL").
		Where("relation.task_id = ?", taskID)
	return current.UnionAll(sources)
}

// Scope membership and coverage differ for IP literals in the domain column.
// Keep that extra match exclusive to the declared-scope queries.
func (s *assetStoreImpl) scopedAssets(declared bool) *bun.SelectQuery {
	network := "ts.net >>= try_inet(a.ip)"
	if declared {
		network = "(ts.net >>= try_inet(a.ip) OR ts.net >>= try_inet(a.domain))"
	}
	return s.core.NewSelect().TableExpr("assets AS a").Distinct().Column("a.id").
		Join(`JOIN task_scope AS ts ON (
		       (ts.kind='company' AND a.company_id=ts.company_id)
		    OR (ts.kind='root_domain' AND a.root_domain=ts.domain)
		    OR (ts.kind='subdomain' AND a.domain=ts.domain)
		    OR (ts.kind IN ('ip','cidr') AND ` + network + `)
		    OR (ts.kind='icp' AND (
		         lower(regexp_replace(COALESCE(a.icp,''), '[[:space:]]+', '', 'g')) = ts.value
		         OR lower(regexp_replace(COALESCE(a.app_icp,''), '[[:space:]]+', '', 'g')) = ts.value
		       ))
		)`)
}

func (s *assetStoreImpl) inDeclaredScope(q *bun.SelectQuery, taskID int64) {
	target := s.scopedAssets(true).Join("JOIN context_tasks AS ctx ON ctx.task_id=ts.task_id")
	q.With("context_tasks", s.directTaskContext(taskID)).Where("id IN (?)", target)
}

func (s *assetStoreImpl) anchoredAssets() *bun.SelectQuery {
	return s.core.NewSelect().TableExpr("exploration_anchors AS ea").
		Join("JOIN exploration_nodes AS en ON en.id=ea.node_id").
		Join("JOIN context_tasks AS ctx ON ctx.exploration_id=en.exploration_id")
}

// HostsByTask reads only task-owned rows. The broader read view must not
// be used for destructive cleanup.
func (s *assetStoreImpl) HostsByTask(taskID int64) ([]string, error) {
	return taskHosts(s.core.NewSelect().TableExpr("assets AS a").Where("? = ANY(a.task_ids)", taskID))
}

func (s *assetStoreImpl) HostsByTaskWithSources(taskID int64) ([]string, error) {
	owned := s.core.NewSelect().TableExpr("assets AS a").Column("a.id").
		Where("EXISTS (SELECT 1 FROM context_tasks ctx WHERE ctx.task_id=ANY(a.task_ids))")
	anchored := s.anchoredAssets().Column("ea.asset_id")
	scoped := s.scopedAssets(false).Join("JOIN context_tasks AS ctx ON ctx.task_id=ts.task_id")
	q := s.core.NewSelect().With("context_tasks", s.directTaskContext(taskID)).
		With("context_assets", owned.Union(anchored).Union(scoped)).
		TableExpr("assets AS a").Join("JOIN context_assets AS ctx ON ctx.id=a.id")
	return taskHosts(q)
}

func taskHosts(q *bun.SelectQuery) ([]string, error) {
	var rows []struct{ Domain, IP, URL string }
	if err := q.Column("a.domain", "a.ip", "a.url").Scan(context.Background(), &rows); err != nil {
		return nil, err
	}
	hosts := make(map[string]struct{})
	for _, row := range rows {
		addAssetHosts(hosts, row.Domain, row.IP, row.URL)
	}
	out := make([]string, 0, len(hosts))
	for host := range hosts {
		out = append(out, host)
	}
	sort.Strings(out)
	return out, nil
}

func addAssetHosts(hosts map[string]struct{}, domain, ip, rawURL string) {
	add := func(host string) {
		host = strings.TrimSpace(strings.ToLower(host))
		if host != "" {
			hosts[host] = struct{}{}
		}
	}
	add(domain)
	add(ip)
	if u, err := url.Parse(rawURL); err == nil {
		add(u.Hostname())
	}
}

// HostsForTaskDeletion returns hosts that belong to the task being deleted and
// are not referenced by any other live task. Current-task candidates include
// both task_ids ownership and exploration anchors so legacy seeded assets (which
// were anchor-only) are covered. Protection is host-wide: if another live task
// references any asset for a candidate host, that host's global traffic remains.
func (s *assetStoreImpl) HostsForTaskDeletion(taskID, explorationID int64) ([]string, error) {
	anchors := s.core.NewSelect().TableExpr("exploration_anchors AS ea").Column("ea.asset_id").
		Join("JOIN exploration_nodes AS n ON n.id=ea.node_id").Where("n.exploration_id = ?", explorationID)
	current := s.core.NewSelect().Table("assets").Column("id").Where("? = ANY(task_ids)", taskID).Union(anchors)
	otherTasks := s.core.NewSelect().TableExpr("tasks AS t").ColumnExpr("1").
		Where("t.id <> ? AND t.deleted_at IS NULL AND t.id=ANY(a.task_ids)", taskID)
	otherAnchors := s.core.NewSelect().TableExpr("exploration_anchors AS ea").ColumnExpr("1").
		Join("JOIN exploration_nodes AS n ON n.id=ea.node_id").
		Join("JOIN tasks AS t ON t.exploration_id=n.exploration_id").
		Where("ea.asset_id=a.id AND t.id <> ? AND t.deleted_at IS NULL", taskID)
	hosts := func(candidate bool) *bun.SelectQuery {
		return s.core.NewSelect().TableExpr("assets AS a").Column("a.domain", "a.ip", "a.url").
			ColumnExpr("? AS candidate", candidate)
	}
	candidateRows := hosts(true).Where("a.id IN (?)", current)
	protectedRows := hosts(false).Where("EXISTS (?) OR EXISTS (?)", otherTasks, otherAnchors)
	query := candidateRows.UnionAll(protectedRows)
	var rows []struct {
		Domain    string
		IP        string
		URL       string
		Candidate bool
	}
	err := query.Scan(context.Background(), &rows)
	if err != nil {
		return nil, err
	}

	candidates := make(map[string]struct{})
	protected := make(map[string]struct{})
	for _, row := range rows {
		dst := protected
		if row.Candidate {
			dst = candidates
		}
		addAssetHosts(dst, row.Domain, row.IP, row.URL)
	}
	out := make([]string, 0, len(candidates))
	for host := range candidates {
		if _, shared := protected[host]; !shared {
			out = append(out, host)
		}
	}
	sort.Strings(out)
	return out, nil
}
