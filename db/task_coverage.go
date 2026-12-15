package db

import (
	"context"
	"maps"
	"slices"
	"strconv"

	"github.com/uptrace/bun"
)

// CoverageAsset is one in-scope asset (used for the untested backlog sample).
type CoverageAsset struct {
	ID    int64  `json:"id"`
	Type  string `json:"type"`
	Label string `json:"label"`
}

// CoverageByType is per-asset-type coverage: total in scope vs tested.
type CoverageByType struct {
	Type   string `json:"type"`
	Total  int    `json:"total"`
	Tested int    `json:"tested"`
}

// Coverage is a task's rough asset test coverage — a reference figure for the agent,
// NOT a precise metric. Denominator = assets matching any active task_scope row;
// Tested = those anchored to at least one fact node in the exploration.
type Coverage struct {
	Enabled     bool             `json:"enabled"`     // 资产覆盖度功能是否开启；false 时其余字段为零值
	ScopeRows   int              `json:"scope_rows"`  // 0 → 范围未锚定
	Denominator int              `json:"denominator"` // 范围内资产数
	Tested      int              `json:"tested"`      // 已测(约)
	Pct         *float64         `json:"pct"`         // 覆盖度；分母 0 时 null
	ByType      []CoverageByType `json:"by_type"`     // 按资产类型的 总数/已测
}

// CoverageEnabled reports whether a task has the asset-coverage feature turned on
// (tasks.coverage_enabled). Missing row / error → true (fail open to the default),
// so unknown/legacy tasks keep the historical behavior. taskID<=0 → true.
func (s *assetStoreImpl) CoverageEnabled(taskID int64) bool {
	if taskID <= 0 {
		return true
	}
	var enabled bool
	if err := s.db.Core.NewSelect().Table("tasks").ColumnExpr("COALESCE(coverage_enabled,true)").Where("id = ?", taskID).Scan(context.Background(), &enabled); err != nil {
		return true
	}
	return enabled
}

// coverageQuery builds the target and tested sets on one executor. Only the
// inherited view extends the denominator with exploration anchors.
func (s *assetStoreImpl) coverageQuery(taskID, expID int64, withSources bool) *bun.SelectQuery {
	const label = "COALESCE(a.url,a.domain,a.ip,a.app_name,a.root_domain,'') AS label"
	q := s.db.Core.NewSelect()
	target := s.scopedAssets(false).Column("a.type").ColumnExpr(label)
	tested := s.db.Core.NewSelect().TableExpr("exploration_anchors AS ea").Distinct().Column("ea.asset_id").
		Join("JOIN exploration_nodes AS en ON en.id=ea.node_id").Where("en.kind='fact'")
	if withSources {
		q.With("context_tasks", s.directTaskContext(taskID))
		anchored := s.anchoredAssets().Join("JOIN assets AS a ON a.id=ea.asset_id").
			Column("a.id", "a.type").ColumnExpr(label)
		target.Join("JOIN context_tasks AS ctx ON ctx.task_id=ts.task_id").Union(anchored)
		tested.Join("JOIN context_tasks AS ctx ON ctx.exploration_id=en.exploration_id")
	} else {
		target.Where("ts.task_id = ?", taskID)
		tested.Where("en.exploration_id = ?", expID)
	}
	return q.With("target", target).With("tested", tested)
}

func (s *assetStoreImpl) TaskCoverage(taskID, expID int64) (*Coverage, error) {
	return s.taskCoverage(taskID, expID, false)
}

func (s *assetStoreImpl) TaskCoverageWithSources(taskID int64) (*Coverage, error) {
	return s.taskCoverage(taskID, 0, true)
}

func (s *assetStoreImpl) taskCoverage(taskID, expID int64, withSources bool) (*Coverage, error) {
	ctx := context.Background()
	cov := &Coverage{ByType: []CoverageByType{}}
	scope := s.db.Core.NewSelect().TableExpr("task_scope AS ts")
	if withSources {
		scope.With("context_tasks", s.directTaskContext(taskID)).Join("JOIN context_tasks AS ctx ON ctx.task_id=ts.task_id")
	} else {
		scope.Where("ts.task_id = ?", taskID)
	}
	// Preserve the best-effort scope count even when only the totals are available.
	cov.ScopeRows, _ = scope.Count(ctx)
	err := s.coverageQuery(taskID, expID, withSources).Table("target").
		Column("type").ColumnExpr("count(*) AS total").
		ColumnExpr("count(*) FILTER (WHERE id IN (SELECT asset_id FROM tested)) AS tested").
		Group("type").Order("type").Scan(ctx, &cov.ByType)
	if err != nil {
		return nil, err
	}
	for _, bt := range cov.ByType {
		cov.Denominator += bt.Total
		cov.Tested += bt.Tested
	}
	if cov.Denominator > 0 {
		pct := float64(cov.Tested) / float64(cov.Denominator)
		cov.Pct = &pct
	}
	return cov, nil
}

func (s *assetStoreImpl) ListUntestedAssets(taskID, expID int64, typ string, limit, offset int) ([]CoverageAsset, int, error) {
	return s.listUntested(taskID, expID, typ, limit, offset, false)
}

func (s *assetStoreImpl) ListUntestedAssetsWithSources(taskID int64, typ string, limit, offset int) ([]CoverageAsset, int, error) {
	return s.listUntested(taskID, 0, typ, limit, offset, true)
}

func (s *assetStoreImpl) listUntested(taskID, expID int64, typ string, limit, offset int, withSources bool) ([]CoverageAsset, int, error) {
	if limit <= 0 {
		limit = 10
	}
	ctx := context.Background()
	q := s.coverageQuery(taskID, expID, withSources).Table("target").
		Where("id NOT IN (SELECT asset_id FROM tested)")
	if typ != "" {
		filterAssetType(q, typ)
	}
	// Only the inherited view historically treats a failed count as fatal.
	total, err := q.Count(ctx)
	if err != nil && withSources {
		return nil, 0, err
	}
	out := []CoverageAsset{}
	err = q.Column("id", "type", "label").Order("id").Limit(limit).Offset(max(offset, 0)).Scan(ctx, &out)
	if err != nil {
		return nil, total, err
	}
	return out, total, nil
}

// CoverageGraphNode is one node of the asset coverage graph. Node identity is a
// string key: an asset row is "a:<id>", a company is "c:<id>", and a root domain
// with no asset row of its own is the synthetic "r:<domain>". Out-of-scope
// connector nodes (roots pulled in only to link subdomains, and the companies
// above them) carry InScope=false and are rendered gray.
type CoverageGraphNode struct {
	Key         string `json:"key"`
	Kind        string `json:"kind"` // company|root_domain|subdomain|ip|service|app|endpoint
	Label       string `json:"label"`
	Tested      bool   `json:"tested"`
	InScope     bool   `json:"in_scope"`
	AssetID     int64  `json:"asset_id,omitempty"` // 0 for company / synthetic root
	CompanyID   int64  `json:"company_id,omitempty"`
	Domain      string `json:"domain,omitempty"`
	RootDomain  string `json:"root_domain,omitempty"`
	IP          string `json:"ip,omitempty"`
	URL         string `json:"url,omitempty"`
	Port        int    `json:"port,omitempty"`
	ServiceType string `json:"service_type,omitempty"`
	AppName     string `json:"app_name,omitempty"`
	PageTitle   string `json:"page_title,omitempty"`
	StatusCode  int    `json:"status_code,omitempty"`
}

// CoverageGraphEdge is a child→parent containment link (endpoint→service→
// subdomain/ip→root_domain→company, app→company).
type CoverageGraphEdge struct {
	Src string `json:"src"`
	Dst string `json:"dst"`
}

// CoverageGraphData is the whole graph for one task.
type CoverageGraphData struct {
	Nodes []CoverageGraphNode `json:"nodes"`
	Edges []CoverageGraphEdge `json:"edges"`
}

func assetKey(id int64) string   { return "a:" + strconv.FormatInt(id, 10) }
func companyKey(id int64) string { return "c:" + strconv.FormatInt(id, 10) }

// hostPortOf returns the (host, port) a service / endpoint node hangs off — the
// domain if set, otherwise the URL host, otherwise the IP.
func hostPortOf(n *CoverageGraphNode) (string, int) {
	host, port := n.Domain, n.Port
	if host == "" && n.URL != "" {
		h, p, _ := parseURL(normalizeURL(n.URL))
		host = h
		if port == 0 {
			port = p
		}
	}
	if host == "" {
		host = n.IP
	}
	return host, port
}

// BuildCoverageGraph assembles the full coverage graph for a task and its direct
// read-only sources: every in-scope asset plus connector root domains/companies,
// with current-or-source fact anchors reflected in Tested. The legacy expID
// argument is retained for API compatibility; the task registry is authoritative.
func (s *assetStoreImpl) BuildCoverageGraph(taskID, _ int64) (*CoverageGraphData, error) {
	g := &CoverageGraphData{Nodes: []CoverageGraphNode{}, Edges: []CoverageGraphEdge{}}
	if taskID <= 0 {
		return g, nil
	}
	ctx := context.Background()
	var rows []CoverageGraphNode
	err := s.coverageQuery(taskID, 0, true).TableExpr("assets AS a").
		ColumnExpr("a.id AS asset_id, a.type AS kind").
		Column("a.company_id", "a.domain", "a.root_domain", "a.ip", "a.url", "a.port", "a.service_type", "a.app_name", "a.page_title", "a.status_code").
		ColumnExpr("a.id IN (SELECT asset_id FROM tested) AS tested").
		Join("JOIN target AS t ON t.id=a.id").Order("a.id").Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}

	byKey := map[string]*CoverageGraphNode{}
	rootByDomain := map[string]string{} // root domain → node key
	subByDomain := map[string]string{}  // subdomain    → node key
	ipByAddr := map[string]string{}     // ip literal   → node key
	svcByHostPort := map[string]string{}
	svcByHost := map[string]string{}
	companyIDs := map[int64]bool{} // referenced company ids (need a node)

	add := func(n CoverageGraphNode) *CoverageGraphNode {
		if _, ok := byKey[n.Key]; ok {
			return byKey[n.Key]
		}
		g.Nodes = append(g.Nodes, n)
		p := &g.Nodes[len(g.Nodes)-1]
		byKey[n.Key] = p
		return p
	}

	for _, n := range rows {
		n.Key = assetKey(n.AssetID)
		n.InScope = true
		n.Label = coverageNodeLabel(&n)
		p := add(n)
		switch n.Kind {
		case "root_domain":
			if n.Domain != "" {
				rootByDomain[n.Domain] = p.Key
			}
		case "subdomain":
			if n.Domain != "" {
				subByDomain[n.Domain] = p.Key
			}
		case "ip":
			if n.IP != "" {
				ipByAddr[n.IP] = p.Key
			}
		case "service":
			host, port := hostPortOf(p)
			if host != "" {
				svcByHost[host] = p.Key
				svcByHostPort[host+"|"+strconv.Itoa(port)] = p.Key
			}
		}
		if n.CompanyID > 0 {
			companyIDs[n.CompanyID] = true
		}
	}

	// Connector root domains: any subdomain whose root domain is not itself an
	// in-scope node. Pull the real asset row if one exists (so the drawer shows
	// real detail), else synthesize a bare "r:<domain>" placeholder. Both gray.
	missingRoots := map[string]bool{}
	for _, n := range g.Nodes {
		if n.Kind == "subdomain" && n.RootDomain != "" {
			if _, ok := rootByDomain[n.RootDomain]; !ok {
				missingRoots[n.RootDomain] = true
			}
		}
	}
	if len(missingRoots) > 0 {
		var roots []struct {
			ID, CompanyID int64
			Domain        string
		}
		// Connector metadata is best effort. A missing root still gets a synthetic node.
		_ = s.db.Core.NewSelect().Table("assets").Column("id", "company_id", "domain").
			Where("type = 'root_domain'").Where("domain IN (?)", bun.In(slices.Collect(maps.Keys(missingRoots)))).
			Order("id").Scan(ctx, &roots)
		for _, root := range roots {
			node := CoverageGraphNode{Key: assetKey(root.ID), Kind: "root_domain", AssetID: root.ID,
				CompanyID: root.CompanyID, Domain: root.Domain, Label: root.Domain}
			add(node)
			rootByDomain[root.Domain] = node.Key
			delete(missingRoots, root.Domain)
			if root.CompanyID > 0 {
				companyIDs[root.CompanyID] = true
			}
		}
		for _, root := range slices.Sorted(maps.Keys(missingRoots)) {
			node := CoverageGraphNode{Key: "r:" + root, Kind: "root_domain", Domain: root, Label: root}
			add(node)
			rootByDomain[root] = node.Key
		}
	}

	if len(companyIDs) > 0 {
		var companies []struct {
			ID   int64
			Name string
		}
		_ = s.db.Core.NewSelect().Table("companies").Column("id", "name").
			Where("id IN (?)", bun.In(slices.Collect(maps.Keys(companyIDs)))).Order("id").Scan(ctx, &companies)
		for _, company := range companies {
			add(CoverageGraphNode{Key: companyKey(company.ID), Kind: "company", CompanyID: company.ID, Label: company.Name})
		}
	}

	// Derived containment edges (only when the parent node exists).
	link := func(childKey, parentKey string) {
		if parentKey == "" || parentKey == childKey {
			return
		}
		if _, ok := byKey[parentKey]; !ok {
			return
		}
		g.Edges = append(g.Edges, CoverageGraphEdge{Src: childKey, Dst: parentKey})
	}
	firstOf := func(keys ...string) string {
		for _, k := range keys {
			if k != "" {
				if _, ok := byKey[k]; ok {
					return k
				}
			}
		}
		return ""
	}
	for i := range g.Nodes {
		n := &g.Nodes[i]
		switch n.Kind {
		case "subdomain":
			link(n.Key, rootByDomain[n.RootDomain])
		case "root_domain", "app", "ip":
			if n.CompanyID > 0 {
				link(n.Key, companyKey(n.CompanyID))
			}
		case "service":
			link(n.Key, firstOf(subByDomain[n.Domain], ipByAddr[n.IP], rootByDomain[n.RootDomain]))
		case "endpoint":
			host, port := hostPortOf(n)
			parent := firstOf(
				svcByHostPort[host+"|"+strconv.Itoa(port)], svcByHost[host],
				subByDomain[host], subByDomain[n.Domain], ipByAddr[host], ipByAddr[n.IP],
				rootByDomain[n.RootDomain])
			link(n.Key, parent)
		}
	}
	return g, nil
}

// coverageNodeLabel picks the human label for a coverage-graph node.
func coverageNodeLabel(n *CoverageGraphNode) string {
	switch n.Kind {
	case "endpoint", "service":
		if n.URL != "" {
			return n.URL
		}
	case "app":
		if n.AppName != "" {
			return n.AppName
		}
	}
	for _, v := range []string{n.URL, n.Domain, n.IP, n.AppName, n.RootDomain} {
		if v != "" {
			return v
		}
	}
	return n.Key
}
