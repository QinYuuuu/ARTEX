package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

type RecordFindingInput = dto.RecordFindingInput

type RecordedFinding = dto.RecordedFinding

// FindingStore borrows the shared pool and preserves the existing atomic writes.
// Status notification registration and node mirroring remain in their original
// transactions; a PATCH with several fields remains an ordered series of writes.
type FindingStore interface {
	AddFinding(taskID, nodeID int64, vulnclass, name, severity, summary, evidence, worker string, assetIDs []int64) (int64, error)
	ListFindings(limit int) ([]*DBFinding, error)
	ListFindingsPage(f FindingFilter, page, pageSize int) ([]*DBFinding, int, error)
	ListFindingGroups(f FindingFilter, page, pageSize int) ([]FindingGroup, int, int, error)
	ListFindingsForExport(f FindingFilter, ids []int64) ([]*DBFinding, error)
	GetFinding(id int64) (*DBFinding, error)
	DeleteFinding(id int64) (n int64, err error)
	DeleteFindingsByTask(taskID int64) (int64, error)
	SetFindingStatus(id int64, status string) (int64, error)
	SetFindingReportByNodeID(nodeID int64, report string) (int64, error)
	SetFindingSeverity(id int64, severity string) (int64, error)
	SetFindingName(id int64, name string) (int64, error)
	SetFindingVulnClass(id int64, vulnclass string) (int64, error)
	FindingMetaByNodeID(taskID int64) (map[int64]FindingMeta, error)
	SetFindingReportVersionByNodeID(ctx context.Context, nodeID int64, report string, version *int64) (int64, error)
	FindingIDByNodeID(nodeID int64) (id int64, err error)
	BuildFindingAssetTree(f FindingFilter) (*FindingAssetTree, error)
	SetFindingStatusWithNotify(context.Context, int64, string) (string, bool, bool, error)
}
type findingStore struct{ db *DB }

var _ FindingStore = (*findingStore)(nil)

// NewFindingStore borrows the initialized shared connection.
func NewFindingStore() FindingStore {
	return NewFindingStoreWithDB(GetDB())
}

func NewFindingStoreWithDB(d *DB) FindingStore {
	if d == nil {
		return nil
	}
	return &findingStore{d}
}

// DBFinding is a row in the standalone findings table. It persists across task
// deletion unless the caller explicitly requests related finding cleanup.
type DBFinding struct {
	TrafficCount          int
	EvidenceVersion       int64
	ReportEvidenceVersion int64
	TrafficBindings       []FindingTrafficBinding // populated only for export

	ID              int64
	TaskID          *int64
	NodeID          *int64
	VulnClass       string
	Name            string // 漏洞名称(可读标题);为空时前端回退展示 VulnClass
	Severity        string
	Summary         string
	Evidence        string
	Worker          string
	AssetIDs        []int64
	Status          string
	Report          string // 详细报告(Markdown);仅 GetFinding 填充,列表查询不带
	CreatedAt       time.Time
	TaskDescription string // populated via LEFT JOIN on tasks
}

// Finding triage states (findings.status).
const (
	FindingPending       = "pending"        // 待处理
	FindingInProgress    = "in_progress"    // 处理中
	FindingConfirmed     = "confirmed"      // 已确认(真实漏洞,未修复)
	FindingResolved      = "resolved"       // 已处理
	FindingFixed         = "fixed"          // 已修复
	FindingFalsePositive = "false_positive" // 误报
	FindingIgnored       = "ignored"        // 忽略
	FindingDuplicate     = "duplicate"      // 重复
	FindingRiskAccepted  = "risk_accepted"  // 风险接受
)

// ValidFindingStatus reports whether s is a known triage state.
func ValidFindingStatus(s string) bool {
	switch s {
	case FindingPending, FindingInProgress, FindingConfirmed, FindingResolved, FindingFixed,
		FindingFalsePositive, FindingIgnored, FindingDuplicate, FindingRiskAccepted:
		return true
	}
	return false
}

// Finding severity levels (findings.severity).
const (
	SeverityCritical = "critical" // 严重
	SeverityHigh     = "high"     // 高
	SeverityMedium   = "medium"   // 中
	SeverityLow      = "low"      // 低
)

// ValidSeverity reports whether s is a known severity level.
func ValidSeverity(s string) bool {
	switch s {
	case SeverityCritical, SeverityHigh, SeverityMedium, SeverityLow:
		return true
	}
	return false
}

const findingSeverityRank = `CASE f.severity WHEN 'critical' THEN 4 WHEN 'high' THEN 3 WHEN 'medium' THEN 2 WHEN 'low' THEN 1 ELSE 0 END`

func joinedFindings(core bun.IDB) *bun.SelectQuery {
	return core.NewSelect().TableExpr("findings AS f").Join("LEFT JOIN tasks AS t ON t.id = f.task_id")
}

// Only detail and export callers add f.report. Decode asset IDs best-effort,
// as legacy rows can contain JSON values other than arrays of integers.
func readFindings(q *bun.SelectQuery) ([]*DBFinding, error) {
	var rows []struct {
		*DBFinding
		RawAssets []byte
	}
	err := q.Column("f.id", "f.task_id", "f.node_id", "f.name", "f.severity", "f.summary", "f.evidence", "f.worker",
		"f.created_at", "f.evidence_version", "f.report_evidence_version").
		ColumnExpr("f.vulnclass AS vuln_class, f.asset_ids AS raw_assets, COALESCE(f.status,'pending') AS status").
		ColumnExpr("t.description AS task_description").
		ColumnExpr("(SELECT count(*) FROM finding_traffic_bindings b WHERE b.finding_id = f.id) AS traffic_count").
		Scan(context.Background(), &rows)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	out := make([]*DBFinding, len(rows))
	for i, row := range rows {
		_ = json.Unmarshal(row.RawAssets, &row.AssetIDs)
		out[i] = row.DBFinding
	}
	return out, nil
}

// ListFindings returns all findings (newest first), joined with task description.
// Kept for the dashboard's summary; the paginated 发现 page uses ListFindingsPage.
func (d *findingStore) ListFindings(limit int) ([]*DBFinding, error) {
	if limit <= 0 {
		limit = 500
	}
	return readFindings(joinedFindings(d.db.Core).Order("f.created_at DESC").Limit(limit))
}

// FindingFilter narrows a paginated findings query. Empty-string fields mean "no
// filter on that column". Sort is "severity" (severity desc, then newest) or
// anything else (newest first).
type FindingFilter struct {
	Severity  string // high | medium | low
	Status    string // pending | false_positive | ignored | resolved
	VulnClass string
	TaskID    string // 任务 id(字符串形式;空/非法 = 不按任务筛选)
	Query     string // 名称/类型/摘要/证据/报告正文的模糊检索关键词
	Sort      string // "severity" | "time"
	// AssetScope 是资产树的节点 key(a:<id> / c:<id> / r:<domain> / __none__),
	// 选中一个节点等于选中它的整棵子树。空 = 不按资产筛选。
	AssetScope string

	// 下面三个由 applyAssetScope 从 AssetScope 解析而来,调用方不用设置。
	assetIDs  []int64 // 子树里所有资产 id
	assetNone bool    // 只要「未关联资产」的发现
	assetMiss bool    // 选中的节点在当前筛选下不存在 → 结果恒空
}

// FindingUnassignedTask is the task filter sentinel for findings whose task is
// absent. That includes rows created without a task and rows retained after their
// originating task was deleted (the findings FK is ON DELETE SET NULL).
const FindingUnassignedTask = "__unassigned__"

// Keep the list, groups, export and asset tree on the same predicates. Asset
// scope is resolved separately because the tree itself ignores the selection.
func (d *findingStore) filteredFindings(f FindingFilter) *bun.SelectQuery {
	q := joinedFindings(d.db.Core)
	if err := postgresTextError(f.Severity, f.Status, f.VulnClass, f.Query); err != nil {
		return q.Err(err)
	}
	if f.Severity != "" {
		q.Where("f.severity = ?", f.Severity)
	}
	if f.Status != "" {
		q.Where("f.status = ?", f.Status)
	}
	if f.VulnClass != "" {
		q.Where("f.vulnclass = ?", f.VulnClass)
	}
	if f.TaskID == FindingUnassignedTask {
		q.Where("f.task_id IS NULL OR t.id IS NULL")
	} else if tid, err := strconv.ParseInt(f.TaskID, 10, 64); err == nil && tid > 0 {
		q.Where("f.task_id = ?", tid)
	}
	switch {
	case f.assetMiss:
		q.Where("FALSE")
	case f.assetNone:
		// A finding whose assets have all been deleted belongs to the same
		// unassigned bucket as one that never had asset IDs.
		linked := d.db.Core.NewSelect().TableExpr("jsonb_array_elements_text(f.asset_ids) AS e(v)").
			ColumnExpr("1").Join("JOIN assets AS a ON a.id = e.v::bigint")
		q.Where("jsonb_array_length(COALESCE(f.asset_ids, '[]'::jsonb)) = 0 OR NOT EXISTS (?)", linked)
	case len(f.assetIDs) > 0:
		q.Where("f.asset_ids @> ANY(?::jsonb[])", pgdialect.Array(assetIDContainments(f.assetIDs)))
	}
	if term := strings.TrimSpace(f.Query); term != "" {
		escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(term)
		q.Where(`COALESCE(f.name,'') ILIKE ?0 ESCAPE '\' OR
			f.vulnclass ILIKE ?0 ESCAPE '\' OR f.summary ILIKE ?0 ESCAPE '\' OR
			f.evidence ILIKE ?0 ESCAPE '\' OR COALESCE(f.report,'') ILIKE ?0 ESCAPE '\'`, "%"+escaped+"%")
	}
	return q
}

// ListFindingsPage returns one page of findings matching the filter, plus the
// total count of matching rows (for the frontend pager). page is 1-based.
func (d *findingStore) ListFindingsPage(f FindingFilter, page, pageSize int) ([]*DBFinding, int, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	f, err := d.applyAssetScope(f)
	if err != nil {
		return nil, 0, err
	}
	q := d.filteredFindings(f)
	total, err := q.Count(context.Background())
	if err != nil {
		return nil, 0, err
	}
	// Check the page before multiplying to avoid overflow for large inputs.
	if total == 0 || page > (total-1)/pageSize+1 {
		return []*DBFinding{}, total, nil
	}
	if f.Sort == "severity" {
		q.OrderExpr(findingSeverityRank + " DESC")
	}
	out, err := readFindings(q.Order("f.created_at DESC", "f.id DESC").
		Limit(pageSize).Offset((page - 1) * pageSize))
	return out, total, err
}

// FindingGroup is one task-level bucket in the global findings view. TaskID is
// nil for both findings that never had a task and findings retained after task
// deletion; those records intentionally share one "unassigned/deleted" bucket.
type FindingGroup struct {
	TaskID          *int64    `json:"task_id"`
	TaskName        string    `json:"task_name"` // 可选任务名称;空=未命名
	TaskDescription string    `json:"task_description"`
	TaskStatus      string    `json:"task_status"`
	Count           int       `json:"count" bun:"finding_count"`
	Critical        int       `json:"critical"`
	High            int       `json:"high"`
	Medium          int       `json:"medium"`
	Low             int       `json:"low"`
	LastFoundAt     time.Time `json:"last_found_at"`
}

// ListFindingGroups returns a page of task groups matching the same filters as
// ListFindingsPage. The group count and finding count are independent totals so
// clients can page groups without losing the exact export/selection count.
func (d *findingStore) ListFindingGroups(f FindingFilter, page, pageSize int) ([]FindingGroup, int, int, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 10
	}
	f, err := d.applyAssetScope(f)
	if err != nil {
		return nil, 0, 0, err
	}
	grouped := d.filteredFindings(f).ColumnExpr("count(*) AS finding_count").
		Group("t.id", "t.name", "t.description", "t.status", "t.paused", "t.queued")
	var groupTotal, findingTotal int
	err = d.db.Core.NewSelect().TableExpr("(?) AS grouped_findings", grouped).
		ColumnExpr("count(*), COALESCE(SUM(finding_count),0)").Scan(context.Background(), &groupTotal, &findingTotal)
	if err != nil {
		return nil, 0, 0, err
	}
	if groupTotal == 0 || page > (groupTotal-1)/pageSize+1 {
		return []FindingGroup{}, groupTotal, findingTotal, nil
	}
	if f.Sort == "severity" {
		grouped.OrderExpr("MAX(" + findingSeverityRank + ") DESC")
	}
	groups := []FindingGroup{}
	err = grouped.ColumnExpr("t.id AS task_id, t.name AS task_name, t.description AS task_description").
		ColumnExpr(`CASE
			WHEN t.status IN ('done','failed','timeout') THEN t.status
			WHEN t.queued THEN 'queued'
			WHEN t.paused THEN 'paused'
			ELSE t.status END AS task_status`).
		ColumnExpr("COUNT(*) FILTER (WHERE f.severity='critical') AS critical").
		ColumnExpr("COUNT(*) FILTER (WHERE f.severity='high') AS high").
		ColumnExpr("COUNT(*) FILTER (WHERE f.severity='medium') AS medium").
		ColumnExpr("COUNT(*) FILTER (WHERE f.severity='low') AS low").
		ColumnExpr("MAX(f.created_at) AS last_found_at").
		OrderExpr("MAX(f.created_at) DESC, t.id DESC NULLS LAST").
		Limit(pageSize).Offset((page-1)*pageSize).Scan(context.Background(), &groups)
	if err != nil {
		return nil, 0, 0, err
	}
	return groups, groupTotal, findingTotal, nil
}

// ListFindingsForExport returns findings for the 发现 page 导出功能，携带完整
// report 字段、不分页。ids 非空时按这批 finding id 精确导出(勾选导出),忽略
// filter;ids 为空时按 filter 导出(导出当前筛选/全部)。结果按严重等级降序、
// 再按时间倒序,与「导出汇总报告」的分组顺序一致。
func (d *findingStore) ListFindingsForExport(f FindingFilter, ids []int64) ([]*DBFinding, error) {
	var q *bun.SelectQuery
	if len(ids) > 0 {
		q = joinedFindings(d.db.Core).Where("f.id IN (?)", bun.In(ids))
	} else {
		scoped, err := d.applyAssetScope(f)
		if err != nil {
			return nil, err
		}
		q = d.filteredFindings(scoped)
	}
	return readFindings(q.Column("f.report").OrderExpr(findingSeverityRank + " DESC").Order("f.created_at DESC"))
}

// FindingSeverityCounts breaksa task's findings down by severity for the task
// list (severity 白名单外/为空的记录不计入任一档)。
type FindingSeverityCounts struct{ Critical, High, Medium, Low int }

func findingSeverityColumns(q *bun.SelectQuery) *bun.SelectQuery {
	return q.ColumnExpr("COUNT(*) FILTER (WHERE severity='critical') AS critical").
		ColumnExpr("COUNT(*) FILTER (WHERE severity='high') AS high").
		ColumnExpr("COUNT(*) FILTER (WHERE severity='medium') AS medium").
		ColumnExpr("COUNT(*) FILTER (WHERE severity='low') AS low")
}

// FindingStats is the whole-table aggregate powering the 发现 page's stat cards
// and vuln-class filter — computed server-side so it stays exact regardless of
// pagination.
type FindingStats struct {
	Total       int                 `json:"total"`
	Pending     int                 `json:"pending"`
	Critical    int                 `json:"critical"`
	High        int                 `json:"high"`
	Medium      int                 `json:"medium"`
	Low         int                 `json:"low"`
	VulnClasses []string            `json:"vulnclasses"`
	Tasks       []FindingTaskOption `json:"tasks"` // 有漏洞的任务(供「按任务」下拉)
}

// FindingTaskOption is one entry in the 发现 page's 任务 filter: a task that has at
// least one finding, with its description and finding count. Description is empty when
// the task has since been deleted (finding rows persist), so the frontend falls back to
// the id.
type FindingTaskOption struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"` // 可选任务名称;空=未命名
	Description string `json:"description"`
	Count       int    `json:"count"`
}

// FindingStats returns whole-table counts (by severity + pending) and the sorted
// set of distinct vuln classes.
func (d *statisticsStoreImpl) FindingStats() (*FindingStats, error) {
	if d.db == nil || d.db.Core == nil {
		return nil, ErrDBUninitialized
	}
	ctx := context.Background()
	st := &FindingStats{VulnClasses: []string{}, Tasks: []FindingTaskOption{}}
	err := d.db.Core.NewSelect().Table("findings").ColumnExpr("COUNT(*) AS total").
		ColumnExpr("COUNT(*) FILTER (WHERE status='pending') AS pending").
		Apply(findingSeverityColumns).Scan(ctx, st)
	if err != nil {
		return nil, err
	}
	err = d.db.Core.NewSelect().Table("findings").Distinct().Column("vulnclass").
		Where("vulnclass <> ''").Order("vulnclass").Scan(ctx, &st.VulnClasses)
	if err != nil {
		return nil, err
	}
	err = joinedFindings(d.db.Core).ColumnExpr("f.task_id AS id, t.name, t.description, count(*) AS count").
		Where("f.task_id IS NOT NULL").Group("f.task_id", "t.name", "t.description").
		OrderExpr("MAX(f.created_at) DESC").Scan(ctx, &st.Tasks)
	if err != nil {
		return nil, err
	}
	return st, nil
}

// GetFinding returns a single finding row (with task_description joined and the
// full Markdown report), or nil when no row has that id. Unlike the list queries
// it also selects `report` — that column is only needed on the detail page.
func (d *findingStore) GetFinding(id int64) (*DBFinding, error) {
	rows, err := readFindings(joinedFindings(d.db.Core).Column("f.report").Where("f.id = ?", id))
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

// AddStandaloneFinding writes a finding to the standalone findings table, which
// persists across task deletion (task_id / node_id become NULL when the task or
// exploration node is deleted). taskID and nodeID may be 0 (stored as NULL).
func (s *explorationStore) AddStandaloneFinding(taskID, nodeID int64, vulnclass, name, severity, summary, evidence, worker string, assetIDs []int64) (int64, error) {
	return s.db.AddFinding(taskID, nodeID, vulnclass, name, severity, summary, evidence, worker, assetIDs)
}

// AddFinding inserts a finding into the standalone findings table. taskID and
// nodeID may be 0 (stored as NULL). name may be "" (frontend falls back to
// vulnclass). Returns the new finding id.
func (d *findingStore) AddFinding(taskID, nodeID int64, vulnclass, name, severity, summary, evidence, worker string, assetIDs []int64) (int64, error) {
	return insertFinding(context.Background(), d.db.Core.NewInsert(), max(nodeID, 0), RecordFindingInput{
		TaskID: max(taskID, 0), VulnClass: vulnclass, Name: name, Severity: severity, Summary: summary,
		Evidence: evidence, Worker: worker, AssetIDs: assetIDs,
	})
}

func insertFinding(ctx context.Context, q *bun.InsertQuery, nodeID int64, in RecordFindingInput) (int64, error) {
	if err := postgresTextError(in.VulnClass, in.Name, in.Severity, in.Summary, in.Evidence, in.Worker); err != nil {
		return 0, err
	}
	if in.AssetIDs == nil {
		in.AssetIDs = []int64{}
	}
	raw, _ := json.Marshal(in.AssetIDs)
	values := map[string]any{
		"task_id": bun.NullZero(in.TaskID), "node_id": bun.NullZero(nodeID),
		"vulnclass": in.VulnClass, "name": in.Name, "severity": in.Severity, "summary": in.Summary,
		"evidence": in.Evidence, "worker": in.Worker, "asset_ids": string(raw),
	}
	var id int64
	err := q.Table("findings").Model(&values).Returning("id").Scan(ctx, &id)
	return id, err
}

// ErrFindingOriginUnavailable means a retained finding no longer has a live
// owning task and finding node from which a follow-up intent can be derived.
var ErrFindingOriginUnavailable = errors.New("finding origin is no longer available")

// AddFindingFollowUpIntent atomically creates a priority-10 human intent from a
// live finding node, copies that finding's asset anchors, records the
// finding --derived_from--> intent lineage edge, and persists its audit activity.
// The returned activity is the committed row and can be broadcast as-is without
// calling AppendActivity again.
func (s *explorationStore) AddFindingFollowUpIntent(expID, findingID, findingNodeID int64, description string, audit Activity) (int64, Activity, error) {
	ctx := context.Background()
	tx, err := s.db.Core.BeginTx(ctx, nil)
	if err != nil {
		return 0, Activity{}, err
	}
	defer tx.Rollback()

	var liveNodeID int64
	err = tx.NewSelect().TableExpr("findings AS f").Column("n.id").
		Join("JOIN tasks AS t ON t.id = f.task_id").
		Join("JOIN exploration_nodes AS n ON n.id = f.node_id AND n.exploration_id = t.exploration_id").
		Where("f.id = ?", findingID).Where("f.node_id = ?", findingNodeID).
		Where("t.exploration_id = ?", expID).Where("n.kind = 'finding'").
		For("SHARE OF f, t, n").Scan(ctx, &liveNodeID)
	if err == sql.ErrNoRows {
		return 0, Activity{}, ErrFindingOriginUnavailable
	}
	if err != nil {
		return 0, Activity{}, err
	}

	var anchors []int64
	if err := tx.NewSelect().Table("exploration_anchors").Column("asset_id").
		Where("node_id = ?", liveNodeID).Order("asset_id").Scan(ctx, &anchors); err != nil {
		return 0, Activity{}, err
	}

	payload := map[string]any{
		"summary":                description,
		"source_finding_id":      findingID,
		"source_finding_node_id": liveNodeID,
	}
	if len(anchors) > 0 {
		payload["asset_ids"] = anchors
	}
	intentID, err := insertExplorationNode(ctx, tx.NewInsert(), expID, KindIntent, payload, 10, "open", "human")
	if err != nil {
		return 0, Activity{}, err
	}
	source := tx.NewSelect().Table("exploration_anchors").ColumnExpr("?::bigint AS node_id", intentID).
		Column("asset_id").Where("node_id = ?", liveNodeID)
	if _, err := tx.NewInsert().Table("exploration_anchors").TableExpr("(?) AS source", source).
		Column("node_id", "asset_id").On("CONFLICT DO NOTHING").Exec(ctx); err != nil {
		return 0, Activity{}, err
	}
	if err := insertExplorationEdge(ctx, tx.NewInsert(), expID, liveNodeID, RelDerivedFrom, intentID); err != nil {
		return 0, Activity{}, err
	}

	audit.NodeID = &intentID
	if summary := strings.TrimSpace(audit.Summary); summary != "" {
		audit.Summary = fmt.Sprintf("%s #%d", summary, intentID)
	} else {
		audit.Summary = ""
	}
	if len(audit.Metadata) == 0 {
		audit.Metadata = json.RawMessage(`{}`)
	}
	// Follow-ups do not belong to a main-agent conversation segment.
	step := audit
	step.MainSeg = nil
	if err := activityInsert(tx, expID, step).Returning("id, created_at").Scan(ctx, &audit.ID, &audit.CreatedAt); err != nil {
		return 0, Activity{}, err
	}
	if err := tx.Commit(); err != nil {
		return 0, Activity{}, err
	}
	return intentID, audit, nil
}

// DeleteFinding removes a finding entirely: the standalone findings row and its
// originating exploration node (kind='finding'), so it disappears from the findings
// list, the per-task 发现 Tab, and the exploration graph alike. Deleting the node
// cascades its edges + node_assets and nulls any activity referencing it. Returns
// rows affected (0 = no finding with that id).
func (d *findingStore) DeleteFinding(id int64) (n int64, err error) {
	ctx := context.Background()
	err = withEvidenceTx(ctx, d.db.Core, func(tx bun.Tx) error {
		if err := lockFindingEvidence(ctx, tx, id, nil); err != nil {
			if errors.Is(err, ErrFindingNotFound) {
				return nil
			}
			return err
		}
		var nodeID sql.NullInt64
		if err := tx.NewDelete().Table("findings").Where("id = ?", id).Returning("node_id").Scan(ctx, &nodeID); err != nil {
			return err
		}
		if nodeID.Valid {
			if _, err := tx.NewDelete().Table("exploration_nodes").Where("id = ?", nodeID.Int64).Where("kind = 'finding'").Exec(ctx); err != nil {
				return err
			}
		}
		n = 1
		return nil
	})
	return
}

// DeleteFindingsByTask removes all findings rows of a task. The originating
// exploration finding nodes are cascade-deleted separately when the task's
// exploration subgraph is dropped. Returns rows deleted.
func (d *findingStore) DeleteFindingsByTask(taskID int64) (int64, error) {
	res, err := d.db.Core.NewDelete().Table("findings").Where("task_id = ?", taskID).Exec(context.Background())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// SetFindingStatus updates one finding's triage state. Returns rows affected.
//
// 底层 setter：只改状态、不登记推送事件。生产代码改状态请走
// SetFindingStatusWithNotify —— 直接调本函数会让「状态变更推送」静默失效。
// 保留它是为了让不关心通知的用例（参数校验、复测流程）能单独驱动状态。
func (d *findingStore) SetFindingStatus(id int64, status string) (int64, error) {
	if err := postgresTextError(status); err != nil {
		return 0, err
	}
	res, err := d.db.Core.NewUpdate().Table("findings").Set("status = ?", status).Where("id = ?", id).Exec(context.Background())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// SetFindingReportByNodeID sets the Markdown report on the standalone finding row
// whose node_id matches — report_finding returns that node id, so an agent tool
// can address the finding it just created. Returns rows affected (0 when no row).
func (d *findingStore) SetFindingReportByNodeID(nodeID int64, report string) (int64, error) {
	return d.SetFindingReportVersionByNodeID(context.Background(), nodeID, report, nil)
}

// setFindingCol updates one text column on the standalone finding row AND mirrors
// the new value into the originating exploration node's payload under the same key, so the
// per-task 发现 Tab (which reads the node payload, not this table) stays in sync.
// Returns rows affected (0 when no finding has that id); the node sync is best-effort.
func (d *findingStore) setFindingCol(id int64, col, val string) (int64, error) {
	if err := postgresTextError(val); err != nil {
		return 0, err
	}
	ctx := context.Background()
	var nodeID sql.NullInt64
	err := d.db.Core.NewUpdate().Table("findings").Set("? = ?", bun.Ident(col), val).
		Where("id = ?", id).Returning("node_id").Scan(ctx, &nodeID)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if nodeID.Valid {
		_, _ = d.db.Core.NewUpdate().Table("exploration_nodes").
			Set("payload = jsonb_set(payload, ARRAY[?]::text[], to_jsonb(?::text))", col, val).
			Where("id = ?", nodeID.Int64).Exec(ctx)
	}
	return 1, nil
}

// SetFindingSeverity updates one finding's severity (+ node payload sync). Returns
// rows affected (0 when no finding has that id).
func (d *findingStore) SetFindingSeverity(id int64, severity string) (int64, error) {
	return d.setFindingCol(id, "severity", severity)
}

// SetFindingName updates one finding's 漏洞名称 (+ node payload sync). Empty name is
// allowed — the frontend falls back to the vuln class for display.
func (d *findingStore) SetFindingName(id int64, name string) (int64, error) {
	return d.setFindingCol(id, "name", name)
}

// SetFindingVulnClass updates one finding's 漏洞类别 (+ node payload sync).
func (d *findingStore) SetFindingVulnClass(id int64, vulnclass string) (int64, error) {
	return d.setFindingCol(id, "vulnclass", vulnclass)
}

// FindingMeta is the standalone-row data (id, triage state, anchored assets) the
// per-task view grafts onto its exploration-node findings.
type FindingMeta struct {
	TrafficCount int

	ID       int64
	Status   string
	AssetIDs []int64
}

// FindingMetaByNodeID maps a task's finding node ids to their standalone-row
// metadata (status + anchored asset ids) via the asset store, so callers holding
// only an AssetStore (e.g. the agent ToolSet) can reach it without a raw *DB.
func (a *assetStoreImpl) FindingMetaByNodeID(taskID int64) (map[int64]FindingMeta, error) {
	return findingMetaByNodeID(a.core.NewSelect(), taskID)
}

// FindingMetaByNodeID maps a task's finding node ids to their standalone-row
// metadata, so the per-task view (which reads exploration nodes) can show and
// edit the same status — and the same anchored assets — as the global 发现 page.
func (d *findingStore) FindingMetaByNodeID(taskID int64) (map[int64]FindingMeta, error) {
	return findingMetaByNodeID(d.db.Core.NewSelect(), taskID)
}

func findingMetaByNodeID(q *bun.SelectQuery, taskID int64) (map[int64]FindingMeta, error) {
	out := map[int64]FindingMeta{}
	if taskID <= 0 {
		return out, nil
	}
	var rows []struct {
		NodeID       int64
		ID           int64
		Status       string
		RawAssets    []byte
		TrafficCount int
	}
	err := q.Table("findings").Column("node_id", "id").
		ColumnExpr("COALESCE(status,'pending') AS status, asset_ids AS raw_assets").
		ColumnExpr("(SELECT count(*) FROM finding_traffic_bindings b WHERE b.finding_id=findings.id) AS traffic_count").
		Where("task_id = ? AND node_id IS NOT NULL", taskID).Scan(context.Background(), &rows)
	if err != nil {
		return out, err
	}
	for _, row := range rows {
		meta := FindingMeta{ID: row.ID, Status: row.Status, TrafficCount: row.TrafficCount}
		_ = json.Unmarshal(row.RawAssets, &meta.AssetIDs)
		out[row.NodeID] = meta
	}
	return out, nil
}

func (d *findingStore) SetFindingReportVersionByNodeID(ctx context.Context, nodeID int64, report string, version *int64) (n int64, err error) {
	err = withEvidenceTx(ctx, d.db.Core, func(tx bun.Tx) error {
		var id int64
		if err := tx.NewSelect().Table("findings").Column("id").Where("node_id = ?", nodeID).Scan(ctx, &id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		if err := lockFindingEvidence(ctx, tx, id, version); err != nil {
			return err
		}
		if err := postgresTextError(report); err != nil {
			return err
		}
		res, err := tx.NewUpdate().Table("findings").Set("report = ?", report).
			Set("report_evidence_version = COALESCE(?::bigint, CASE WHEN evidence_version = 0 THEN 0 ELSE -1 END)", version).
			Where("id = ?", id).Exec(ctx)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return
}

// RecordFinding is the atomic legacy/no-recorder path used by tools and tests.
func (s *explorationStore) RecordFinding(ctx context.Context, in RecordFindingInput) (out *RecordedFinding, err error) {
	err = withEvidenceTx(ctx, s.db.Core, func(tx bun.Tx) error {
		var txErr error
		out, txErr = recordFinding(ctx, tx, in, nil)
		return txErr
	})
	return
}

func (d *findingStore) FindingIDByNodeID(nodeID int64) (id int64, err error) {
	err = d.db.Core.NewSelect().Table("findings").Column("id").Where("node_id = ?", nodeID).Scan(context.Background(), &id)
	return
}

// PopulateFindingTrafficIDs only enriches already-visible nodes. It performs no
// discovery or ID guessing, and leaves the legacy node ID unchanged.
func (s *explorationStore) PopulateFindingTrafficIDs(nodes []*Node) error {
	byID := map[int64]*Node{}
	var ids []int64
	for _, n := range nodes {
		if n == nil || n.Kind != KindFinding || byID[n.ID] != nil {
			continue
		}
		byID[n.ID] = n
		ids = append(ids, n.ID)
	}
	if len(ids) == 0 {
		return nil
	}
	var rows []struct {
		ID, NodeID   int64
		TrafficCount int
	}
	err := s.db.Core.NewSelect().TableExpr("findings AS f").Column("f.id", "f.node_id").
		ColumnExpr("(SELECT count(*) FROM finding_traffic_bindings b WHERE b.finding_id = f.id) AS traffic_count").
		Where("f.node_id IN (?)", bun.In(ids)).Scan(context.Background(), &rows)
	if err != nil {
		return err
	}
	for _, row := range rows {
		n := byID[row.NodeID]
		n.FindingID, n.FindingNodeID, n.TrafficCount = row.ID, row.NodeID, row.TrafficCount
	}
	return nil
}

// RecordFindingTx coordinates finding creation, notification registration and
// evidence binding on the caller's transaction. Notification failure is isolated
// by a savepoint; failures in the remaining writes roll back the entire operation.
func RecordFindingTx(ctx context.Context, tx *sql.Tx, in RecordFindingInput, prepared []PreparedTrafficEvidence) (*RecordedFinding, error) {
	return recordFinding(ctx, legacyEvidenceTx(tx), in, prepared)
}

func recordFinding(ctx context.Context, tx evidenceTx, in RecordFindingInput, prepared []PreparedTrafficEvidence) (*RecordedFinding, error) {
	out, err := createFindingTx(ctx, tx, in)
	if err != nil {
		return nil, err
	}
	assets := in.AssetIDs
	if assets == nil {
		assets = []int64{}
	}
	recordNotificationEventTx(ctx, tx, dto.NotifySnapshot{
		Kind: dto.NotifyEventFindingCreated, FindingID: out.FindingID, TaskID: in.TaskID,
		VulnClass: in.VulnClass, Name: in.Name, Severity: in.Severity, Summary: in.Summary, AssetIDs: assets,
	})
	if err := addFindingTraffic(ctx, tx, out.FindingID, prepared); err != nil {
		return nil, err
	}
	out.Traffic, err = findingTraffic(ctx, tx, out.FindingID)
	return out, err
}

func createFindingTx(ctx context.Context, tx evidenceTx, in RecordFindingInput) (*RecordedFinding, error) {
	if err := lockTaskEvidence(ctx, tx, in.TaskID); err != nil {
		return nil, err
	}
	if in.TaskID > 0 {
		var expID int64
		if err := tx.NewSelect().Table("tasks").Column("exploration_id").Where("id = ?", in.TaskID).Scan(ctx, &expID); err != nil {
			return nil, err
		}
		if expID != in.ExplorationID {
			return nil, errors.New("漏洞所属任务与探索记录不匹配")
		}
	}
	if in.IntentID > 0 {
		ok, err := tx.NewSelect().Table("exploration_nodes").Where("id = ?", in.IntentID).
			Where("exploration_id = ?", in.ExplorationID).Where("kind = 'intent'").Exists(ctx)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errors.New("intent_id 必须是本任务的意图（关联任务意图只读）")
		}
	}
	payload := map[string]any{
		"vulnclass": in.VulnClass, "name": in.Name, "severity": in.Severity, "summary": in.Summary,
		"evidence": map[string]any{"by": in.Worker, "poc": in.Evidence},
	}
	nodeID, err := insertExplorationNode(ctx, tx.NewInsert(), in.ExplorationID, KindFinding, payload, 9, "confirmed", in.Worker)
	if err != nil {
		return nil, err
	}
	for _, asset := range in.AssetIDs {
		if err := insertAnchor(ctx, tx.NewInsert(), nodeID, asset); err != nil {
			return nil, err
		}
	}
	if in.IntentID > 0 {
		if err := insertExplorationEdge(ctx, tx.NewInsert(), in.ExplorationID, in.IntentID, RelYields, nodeID); err != nil {
			return nil, err
		}
	}
	id, err := insertFinding(ctx, tx.NewInsert(), nodeID, in)
	if err != nil {
		return nil, err
	}
	return &RecordedFinding{NodeID: nodeID, FindingID: id}, nil
}

// Manual changes and completed retests lock the same finding before updating
// status. Only a real transition creates an event, isolated by a savepoint.
func setFindingStatusTx(ctx context.Context, tx bun.Tx, id int64, status string) (from string, found bool, changed bool, notified bool, err error) {
	var (
		vulnclass, name, severity, summary string
		taskID                             sql.NullInt64
		assetIDs                           []byte
	)
	scanErr := tx.NewSelect().Table("findings").Column("vulnclass", "name", "severity", "summary", "task_id", "asset_ids", "status").
		Where("id = ?", id).For("UPDATE").Scan(ctx, &vulnclass, &name, &severity, &summary, &taskID, &assetIDs, &from)
	if scanErr == sql.ErrNoRows {
		return "", false, false, false, nil
	}
	if scanErr != nil {
		return "", false, false, false, scanErr
	}
	found = true
	if from == status {
		// 状态没有真的变化就不登记事件：重复提交同一个值、幂等重放都不该
		// 产生推送噪音。
		return from, true, false, false, nil
	}
	if err := postgresTextError(status); err != nil {
		return from, true, false, false, err
	}
	if _, err := tx.NewUpdate().Table("findings").Set("status = ?", status).Where("id = ?", id).Exec(ctx); err != nil {
		return from, true, false, false, err
	}
	var assets []int64
	_ = json.Unmarshal(assetIDs, &assets)
	notified = recordNotificationEventTx(ctx, tx, dto.NotifySnapshot{
		Kind:       dto.NotifyEventFindingStatusChanged,
		FindingID:  id,
		TaskID:     taskID.Int64,
		VulnClass:  vulnclass,
		Name:       name,
		Severity:   severity,
		Summary:    summary,
		AssetIDs:   assets,
		FromStatus: from,
		ToStatus:   status,
	})
	return from, true, true, notified, nil
}

// SetFindingStatusWithNotify 更新漏洞处置状态，并在同一事务里登记一条状态变更
// 推送事件。
//
// 返回 from=变更前的状态；found=漏洞是否存在；notified=事件是否登记成功。
//
// 三条刻意的行为：
//   - 状态未实际变化时不登记事件。前端抽屉重复提交同一个值、或自动化脚本
//     幂等重放，都不该产出推送噪音。
//   - 漏洞不存在时返回 found=false 且不做任何写入，由调用方翻译成 404。
//   - 事件登记失败不影响状态更新（见 recordNotificationEventTx 的保存点说明），
//     所以 notified=false 时状态已经改成功了，调用方不应因此报错。
func (d *findingStore) SetFindingStatusWithNotify(ctx context.Context, id int64, status string) (from string, found bool, notified bool, err error) {
	err = withEvidenceTx(ctx, d.db.Core, func(tx bun.Tx) error {
		var txErr error
		from, found, _, notified, txErr = setFindingStatusTx(ctx, tx, id, status)
		return txErr
	})
	return from, found, notified, err
}

// Legacy DB entry points forward to the table store; queries have one implementation.
func (d *DB) AddFinding(taskID, nodeID int64, vulnclass, name, severity, summary, evidence, worker string, assetIDs []int64) (int64, error) {
	return NewFindingStoreWithDB(d).AddFinding(taskID, nodeID, vulnclass, name, severity, summary, evidence, worker, assetIDs)
}

func (d *DB) ListFindings(limit int) ([]*DBFinding, error) {
	return NewFindingStoreWithDB(d).ListFindings(limit)
}

func (d *DB) ListFindingsPage(f FindingFilter, page, pageSize int) ([]*DBFinding, int, error) {
	return NewFindingStoreWithDB(d).ListFindingsPage(f, page, pageSize)
}

func (d *DB) ListFindingGroups(f FindingFilter, page, pageSize int) ([]FindingGroup, int, int, error) {
	return NewFindingStoreWithDB(d).ListFindingGroups(f, page, pageSize)
}

func (d *DB) ListFindingsForExport(f FindingFilter, ids []int64) ([]*DBFinding, error) {
	return NewFindingStoreWithDB(d).ListFindingsForExport(f, ids)
}

func (d *DB) GetFinding(id int64) (*DBFinding, error) {
	return NewFindingStoreWithDB(d).GetFinding(id)
}

func (d *DB) DeleteFinding(id int64) (n int64, err error) {
	return NewFindingStoreWithDB(d).DeleteFinding(id)
}

func (d *DB) DeleteFindingsByTask(taskID int64) (int64, error) {
	return NewFindingStoreWithDB(d).DeleteFindingsByTask(taskID)
}

func (d *DB) SetFindingStatus(id int64, status string) (int64, error) {
	return NewFindingStoreWithDB(d).SetFindingStatus(id, status)
}

func (d *DB) SetFindingReportByNodeID(nodeID int64, report string) (int64, error) {
	return NewFindingStoreWithDB(d).SetFindingReportByNodeID(nodeID, report)
}

func (d *DB) SetFindingSeverity(id int64, severity string) (int64, error) {
	return NewFindingStoreWithDB(d).SetFindingSeverity(id, severity)
}

func (d *DB) SetFindingName(id int64, name string) (int64, error) {
	return NewFindingStoreWithDB(d).SetFindingName(id, name)
}

func (d *DB) SetFindingVulnClass(id int64, vulnclass string) (int64, error) {
	return NewFindingStoreWithDB(d).SetFindingVulnClass(id, vulnclass)
}

func (d *DB) FindingMetaByNodeID(taskID int64) (map[int64]FindingMeta, error) {
	return NewFindingStoreWithDB(d).FindingMetaByNodeID(taskID)
}

func (d *DB) SetFindingReportVersionByNodeID(ctx context.Context, nodeID int64, report string, version *int64) (int64, error) {
	return NewFindingStoreWithDB(d).SetFindingReportVersionByNodeID(ctx, nodeID, report, version)
}

func (d *DB) FindingIDByNodeID(nodeID int64) (id int64, err error) {
	return NewFindingStoreWithDB(d).FindingIDByNodeID(nodeID)
}

func (d *DB) BuildFindingAssetTree(f FindingFilter) (*FindingAssetTree, error) {
	return NewFindingStoreWithDB(d).BuildFindingAssetTree(f)
}
