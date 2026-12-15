package db

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

const (
	MaxTaskAssetMutationCount = 100
	MaxTaskAssetSummaryRunes  = 500
	defaultTaskAssetSource    = "system"
)

var (
	ErrTaskAssetInvalid       = errors.New("invalid task asset association")
	ErrTaskAssetTaskNotFound  = errors.New("task not found")
	ErrTaskAssetAssetNotFound = errors.New("asset not found")
)

// TaskAssetMutation summarizes one attach request. Attached counts newly added
// associations; Existing counts requested assets that were already on the task.
type TaskAssetMutation struct {
	Requested int `json:"requested"`
	Attached  int `json:"attached"`
	Existing  int `json:"existing"`
}

// IntentAsset describes an asset explicitly anchored to a worker intent.
type IntentAsset struct {
	IntentID      int64  `json:"intent_id"`
	AssetID       int64  `json:"asset_id"`
	Type          string `json:"type"`
	Label         string `json:"label"`
	Source        string `json:"source"`
	SourceSummary string `json:"source_summary"`
	SourceNodeID  *int64 `json:"source_node_id,omitempty"`
	SourceTaskID  int64  `json:"source_task_id"`
	Inherited     bool   `json:"inherited"`
}

func normalizeTaskAssetIDs(ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, fmt.Errorf("%w: asset_ids is required", ErrTaskAssetInvalid)
	}
	seen := make(map[int64]struct{}, len(ids))
	normalized := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, fmt.Errorf("%w: asset id must be positive", ErrTaskAssetInvalid)
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		normalized = append(normalized, id)
		if len(normalized) > MaxTaskAssetMutationCount {
			return nil, fmt.Errorf("%w: at most %d assets per request", ErrTaskAssetInvalid, MaxTaskAssetMutationCount)
		}
	}
	return normalized, nil
}

func normalizeTaskAssetSource(source, summary string) (string, string, error) {
	source = strings.TrimSpace(strings.ToLower(source))
	if source == "" {
		source = defaultTaskAssetSource
	}
	summary = strings.TrimSpace(summary)
	if utf8.RuneCountInString(summary) > MaxTaskAssetSummaryRunes {
		return "", "", fmt.Errorf("%w: source summary exceeds %d characters", ErrTaskAssetInvalid, MaxTaskAssetSummaryRunes)
	}
	return source, summary, nil
}

// SetTaskAssetSource improves the generic trigger-created provenance for one
// existing task association. It never creates or deletes an asset.
func (s *assetStoreImpl) SetTaskAssetSource(taskID, assetID int64, source, summary string, sourceNodeID *int64) error {
	return setTaskAssetSource(context.Background(), s.db.Core, taskID, assetID, source, summary, sourceNodeID)
}

func setTaskAssetSource(ctx context.Context, core bun.IDB, taskID, assetID int64, source, summary string, sourceNodeID *int64) error {
	if taskID <= 0 || assetID <= 0 {
		return fmt.Errorf("%w: task and asset ids must be positive", ErrTaskAssetInvalid)
	}
	source, summary, err := normalizeTaskAssetSource(source, summary)
	if err != nil {
		return err
	}
	if err := postgresTextError(source, summary); err != nil {
		return err
	}
	link := core.NewSelect().TableExpr("tasks AS task").
		ColumnExpr("task.id AS task_id, asset.id AS asset_id").
		ColumnExpr("?::text AS source, ?::text AS source_summary, ?::bigint AS source_node_id", source, summary, sourceNodeID).
		Join("JOIN assets AS asset ON asset.id=? AND task.id=ANY(asset.task_ids)", assetID).
		Where("task.id=? AND task.deleted_at IS NULL", taskID)
	result, err := core.NewInsert().Table("task_asset_links").
		TableExpr("(?) AS link", link).Column("task_id", "asset_id", "source", "source_summary", "source_node_id").
		On("CONFLICT (task_id, asset_id) DO UPDATE").
		Set("source = EXCLUDED.source").Set("source_summary = EXCLUDED.source_summary").
		Set("source_node_id = COALESCE(EXCLUDED.source_node_id, task_asset_links.source_node_id)").
		Exec(ctx)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return fmt.Errorf("%w: task or asset association does not exist", ErrTaskAssetInvalid)
	}
	return nil
}

// RegisterTaskAssetScopes writes normalized rules, associated assets and
// provenance on the same connection under the attribution lock.
func (s *assetStoreImpl) RegisterTaskAssetScopes(scopes []dto.TaskScope) (dto.TaskAssetScopeMutation, error) {
	mutation := dto.TaskAssetScopeMutation{Requested: len(scopes)}
	if len(scopes) == 0 {
		return mutation, fmt.Errorf("%w: scope is required", ErrTaskAssetInvalid)
	}
	taskID := scopes[0].TaskID
	for _, scope := range scopes {
		if scope.TaskID != taskID {
			return mutation, fmt.Errorf("%w: scopes must belong to one task", ErrTaskAssetInvalid)
		}
	}
	err := withCompanyScopeLock(s.db, func(ctx context.Context, tx bun.IDB) error {
		if err := requireAssetTask(ctx, tx, taskID); err != nil {
			return err
		}
		for _, scope := range scopes {
			assetID, existing, err := registerScopeAsset(ctx, tx, scope)
			if err != nil {
				return err
			}
			if assetID > 0 {
				if existing {
					mutation.AssetsExisting++
				} else {
					mutation.AssetsLinked++
				}
				if err := setTaskAssetSource(ctx, tx, taskID, assetID, scope.Source, scope.Reason, nil); err != nil {
					return err
				}
			}
			inserted, err := upsertTaskScope(ctx, tx, scope)
			if err != nil {
				return err
			}
			if inserted {
				mutation.ScopesAdded++
			} else {
				mutation.ScopesExisting++
			}
		}
		return nil
	})
	return mutation, err
}

func requireAssetTask(ctx context.Context, tx bun.IDB, taskID int64) error {
	exists, err := tx.NewSelect().Table("tasks").Where("id = ? AND deleted_at IS NULL", taskID).Exists(ctx)
	if err != nil {
		return err
	}
	if !exists {
		return ErrTaskAssetTaskNotFound
	}
	return nil
}

// Check membership before the upsert changes task_ids. The preceding rows of
// the same batch are visible through the same transaction.
func registerScopeAsset(ctx context.Context, tx bun.IDB, scope dto.TaskScope) (int64, bool, error) {
	q := tx.NewSelect().Table("assets").Where("type = ?", scope.Kind).Where("? = ANY(task_ids)", scope.TaskID)
	var ipValue string
	switch scope.Kind {
	case "root_domain":
		if err := postgresTextError(scope.Domain); err != nil {
			return 0, false, err
		}
		q.Where("domain = ?", scope.Domain)
	case "ip":
		ip, _, err := net.ParseCIDR(scope.Net)
		if err != nil {
			return 0, false, fmt.Errorf("%w: 无效 IP: %s", ErrTaskAssetInvalid, scope.Net)
		}
		ipValue = ip.String()
		q.Where("ip = ?", ipValue)
	case "cidr", "icp", "keyword":
		return 0, false, nil
	default:
		return 0, false, fmt.Errorf("%w: unsupported scope kind %q", ErrTaskAssetInvalid, scope.Kind)
	}
	existing, err := q.Exists(ctx)
	if err != nil {
		return 0, false, err
	}
	var id int64
	if scope.Kind == "ip" {
		id, err = upsertIPTx(ctx, tx, UpsertIPReq{IP: ipValue, TaskID: scope.TaskID})
	} else {
		id, err = upsertRootDomainTx(ctx, tx, UpsertRootDomainReq{Domain: scope.Domain, TaskID: scope.TaskID})
	}
	return id, existing, err
}

// AttachAssetsToTask associates existing global assets with one live task and
// records an operator-authored source summary. Global asset rows are retained.
func (s *assetStoreImpl) AttachAssetsToTask(taskID int64, assetIDs []int64, sourceSummary string) (TaskAssetMutation, error) {
	var mutation TaskAssetMutation
	assetIDs, err := normalizeTaskAssetIDs(assetIDs)
	if err != nil {
		return mutation, err
	}
	_, sourceSummary, err = normalizeTaskAssetSource("manual", sourceSummary)
	if err != nil {
		return mutation, err
	}
	if sourceSummary == "" {
		return mutation, fmt.Errorf("%w: source_summary is required", ErrTaskAssetInvalid)
	}
	mutation.Requested = len(assetIDs)
	err = s.db.RunInTx(context.Background(), func(ctx context.Context, tx Operator) error {
		if err := requireAssetTask(ctx, tx.Core, taskID); err != nil {
			return err
		}
		ids := pgdialect.Array(assetIDs)
		var found, existing int
		err := tx.Core.NewSelect().Table("assets").
			ColumnExpr("count(*), count(*) FILTER (WHERE ?=ANY(task_ids))", taskID).
			Where("id = ANY(?::bigint[])", ids).Scan(ctx, &found, &existing)
		if err != nil {
			return err
		}
		if found != len(assetIDs) {
			return ErrTaskAssetAssetNotFound
		}
		if err := postgresTextError(sourceSummary); err != nil {
			return err
		}
		// The update fires trg_assets_task_links, which creates generic system
		// links. Write the operator's provenance afterwards so it wins.
		_, err = tx.Core.NewUpdate().Table("assets").
			Set("task_ids = CASE WHEN ?0=ANY(task_ids) THEN task_ids ELSE array_append(task_ids,?0::bigint) END", taskID).
			Where("id = ANY(?::bigint[])", ids).Exec(ctx)
		if err != nil {
			return err
		}
		links := tx.Core.NewSelect().Table("assets").
			ColumnExpr("?::bigint AS task_id, id AS asset_id", taskID).
			ColumnExpr("'manual' AS source, ?::text AS source_summary", sourceSummary).
			Where("id = ANY(?::bigint[])", ids)
		_, err = tx.Core.NewInsert().Table("task_asset_links").TableExpr("(?) AS links", links).
			Column("task_id", "asset_id", "source", "source_summary").
			On("CONFLICT (task_id, asset_id) DO UPDATE").Set("source = EXCLUDED.source").
			Set("source_summary = EXCLUDED.source_summary").Set("source_node_id = NULL").Exec(ctx)
		if err != nil {
			return err
		}
		mutation.Existing = existing
		mutation.Attached = len(assetIDs) - existing
		return nil
	})
	return mutation, err
}

// DetachAssetFromTask removes only the task association. The global asset and
// exploration anchors remain available for historical blackboard auditing.
func (s *assetStoreImpl) DetachAssetFromTask(taskID, assetID int64) (bool, error) {
	if taskID <= 0 || assetID <= 0 {
		return false, fmt.Errorf("%w: task and asset ids must be positive", ErrTaskAssetInvalid)
	}
	result, err := s.db.Core.NewUpdate().Table("assets").
		Set("task_ids = array_remove(task_ids,?::bigint)", taskID).
		Where("id = ? AND ? = ANY(task_ids)", assetID, taskID).Exec(context.Background())
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

// IntentAssets returns all local worker targets plus immutable targets from the
// task's direct sources. Inherited non-terminal intents remain hidden, matching
// the existing source-aware session contract.
func (s *assetStoreImpl) IntentAssets(taskID int64) ([]IntentAsset, error) {
	out := []IntentAsset{}
	err := s.db.Core.NewSelect().With("context_tasks", s.directTaskContext(taskID)).
		TableExpr("context_tasks AS ctx").
		ColumnExpr("intent.id AS intent_id, asset.id AS asset_id, asset.type").
		ColumnExpr(`CASE asset.type
         WHEN 'root_domain' THEN COALESCE(asset.domain,'')
         WHEN 'subdomain' THEN COALESCE(asset.domain,'')
         WHEN 'ip' THEN COALESCE(asset.ip,'')
         WHEN 'app' THEN COALESCE(asset.app_name,'')
		 WHEN 'service' THEN COALESCE(NULLIF(asset.url,''), NULLIF(concat_ws(':', COALESCE(NULLIF(asset.domain,''), NULLIF(asset.ip,'')), asset.port::text),''), NULLIF(asset.service_name,''), '#' || asset.id::text)
         WHEN 'endpoint' THEN COALESCE(NULLIF(asset.url,''), '#' || asset.id::text)
         ELSE '#' || asset.id::text
       END AS label`).
		ColumnExpr("COALESCE(link.source,'anchor') AS source").
		ColumnExpr("COALESCE(NULLIF(link.source_summary,''), '意图在黑板中锚定该资产') AS source_summary").
		Column("link.source_node_id", "ctx.inherited").
		ColumnExpr("ctx.task_id AS source_task_id").
		Join("JOIN exploration_nodes AS intent ON intent.exploration_id=ctx.exploration_id AND intent.kind='intent'").
		Join("JOIN exploration_anchors AS anchor ON anchor.node_id=intent.id").
		Join("JOIN assets AS asset ON asset.id=anchor.asset_id").
		Join("LEFT JOIN task_asset_links AS link ON link.task_id=ctx.task_id AND link.asset_id=asset.id").
		Where("NOT ctx.inherited OR intent.state IN ('done','blocked','exhausted','stopped')").
		Order("ctx.inherited", "intent.id DESC", "asset.id").
		Scan(context.Background(), &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Only direct, live sources participate. Never follow source chains recursively.
func (s *assetStoreImpl) directTaskContext(taskID int64) *bun.SelectQuery {
	current := s.db.Core.NewSelect().Table("tasks").
		ColumnExpr("id AS task_id, exploration_id, false AS inherited").
		Where("id = ? AND deleted_at IS NULL", taskID)
	sources := s.db.Core.NewSelect().TableExpr("task_relations AS relation").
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
	return s.db.Core.NewSelect().TableExpr("assets AS a").Distinct().Column("a.id").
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
	return s.db.Core.NewSelect().TableExpr("exploration_anchors AS ea").
		Join("JOIN exploration_nodes AS en ON en.id=ea.node_id").
		Join("JOIN context_tasks AS ctx ON ctx.exploration_id=en.exploration_id")
}

// HostsByTask reads only task-owned rows. The broader read view must not
// be used for destructive cleanup.
func (s *assetStoreImpl) HostsByTask(taskID int64) ([]string, error) {
	return taskHosts(s.db.Core.NewSelect().TableExpr("assets AS a").Where("? = ANY(a.task_ids)", taskID))
}

func (s *assetStoreImpl) HostsByTaskWithSources(taskID int64) ([]string, error) {
	owned := s.db.Core.NewSelect().TableExpr("assets AS a").Column("a.id").
		Where("EXISTS (SELECT 1 FROM context_tasks ctx WHERE ctx.task_id=ANY(a.task_ids))")
	anchored := s.anchoredAssets().Column("ea.asset_id")
	scoped := s.scopedAssets(false).Join("JOIN context_tasks AS ctx ON ctx.task_id=ts.task_id")
	q := s.db.Core.NewSelect().With("context_tasks", s.directTaskContext(taskID)).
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
	return hostsForTaskDeletion(context.Background(), s.db.Core, taskID, explorationID)
}

func hostsForTaskDeletion(ctx context.Context, core bun.IDB, taskID, explorationID int64) ([]string, error) {
	anchors := core.NewSelect().TableExpr("exploration_anchors AS ea").Column("ea.asset_id").
		Join("JOIN exploration_nodes AS n ON n.id=ea.node_id").Where("n.exploration_id = ?", explorationID)
	current := core.NewSelect().Table("assets").Column("id").Where("? = ANY(task_ids)", taskID).Union(anchors)
	otherTasks := core.NewSelect().TableExpr("tasks AS t").ColumnExpr("1").
		Where("t.id <> ? AND t.deleted_at IS NULL AND t.id=ANY(a.task_ids)", taskID)
	otherAnchors := core.NewSelect().TableExpr("exploration_anchors AS ea").ColumnExpr("1").
		Join("JOIN exploration_nodes AS n ON n.id=ea.node_id").
		Join("JOIN tasks AS t ON t.exploration_id=n.exploration_id").
		Where("ea.asset_id=a.id AND t.id <> ? AND t.deleted_at IS NULL", taskID)
	hosts := func(candidate bool) *bun.SelectQuery {
		return core.NewSelect().TableExpr("assets AS a").Column("a.domain", "a.ip", "a.url").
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
	err := query.Scan(ctx, &rows)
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
