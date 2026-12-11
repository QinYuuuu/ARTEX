package exploration

import (
	"context"
	"log"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
)

func (s *service) FindingsReady(context.Context) error {
	if s.findings == nil {
		return apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	return nil
}

func findingFilter(in dto.FindingFilter) db.FindingFilter {
	normalize := func(v string) string {
		if v == "all" {
			return ""
		}
		return v
	}
	return db.FindingFilter{Severity: normalize(in.Severity), Status: normalize(in.Status), VulnClass: normalize(in.VulnClass), TaskID: normalize(in.TaskID), Query: in.Query, Sort: in.Sort, AssetScope: strings.TrimSpace(in.AssetScope)}
}

func findingPage(value, fallback, upper int) int {
	if value <= 0 {
		value = fallback
	}
	if upper > 0 && value > upper {
		value = upper
	}
	return value
}

func (s *service) resolveAssetIDs(ids []int64) map[int64]*db.Asset {
	out := map[int64]*db.Asset{}
	seen := map[int64]bool{}
	var unique []int64
	for _, id := range ids {
		if id > 0 && !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	if len(unique) == 0 {
		return out
	}
	rows, err := s.assets.GetByIDs(unique)
	if err != nil {
		log.Printf("[findings] resolve assets: %v", err)
	}
	for _, row := range rows {
		out[row.ID] = row
	}
	return out
}

func (s *service) findingDTOs(rows []*db.DBFinding) []dto.Finding {
	var ids []int64
	for _, row := range rows {
		ids = append(ids, row.AssetIDs...)
	}
	assets := s.resolveAssetIDs(ids)
	out := make([]dto.Finding, 0, len(rows))
	for _, row := range rows {
		out = append(out, findingFromDB(row, assets))
	}
	return out
}

func (s *service) ownerFindings(owner dto.ExplorationTask, store db.ExplorationStore, inherited bool) ([]dto.Finding, error) {
	nodes, err := store.ListByKind(db.KindFinding, 200)
	if err != nil {
		return nil, err
	}
	id, _ := strconv.ParseInt(owner.ID, 10, 64)
	if inherited {
		for _, node := range nodes {
			node.SourceTaskID = id
			node.Inherited = true
		}
	}
	meta, err := s.findings.FindingMetaByNodeID(id)
	if err != nil {
		log.Printf("[findings] task=%s meta: %v", owner.ID, err)
	}
	var ids []int64
	for _, item := range meta {
		ids = append(ids, item.AssetIDs...)
	}
	return findingDTOsForOwner(owner.ID, owner.Description, nodes, meta, s.resolveAssetIDs(ids)), nil
}

func (s *service) Findings(ctx context.Context, in dto.FindingQuery) (dto.FindingPage, error) {
	out := dto.FindingPage{Items: []dto.Finding{}}
	if in.Task == "" {
		if err := s.FindingsReady(ctx); err != nil {
			return out, err
		}
		if !in.Paged {
			rows, _ := s.findings.ListFindings(500)
			out.Items = s.findingDTOs(rows)
			return out, nil
		}
		out.Paged = true
		out.Page = findingPage(in.Page, 1, 0)
		out.PageSize = findingPage(in.Limit, 20, 200)
		rows, total, err := s.findings.ListFindingsPage(findingFilter(in.Filter), out.Page, out.PageSize)
		if err != nil {
			return out, err
		}
		out.Items, out.Total = s.findingDTOs(rows), total
		return out, nil
	}
	task, ok := s.runtime.ResolveTask(in.Task)
	if !ok {
		return out, nil
	}
	store := s.store(task.ExplorationID)
	rows, err := s.ownerFindings(task, store, false)
	if err != nil {
		return out, err
	}
	out.Items = rows
	sources, err := store.DirectSources()
	if err != nil {
		return out, err
	}
	for _, source := range sources {
		sourceStore := store.ForExploration(source.ExplorationID)
		rows, err := s.ownerFindings(dto.ExplorationTask{ID: i64s(source.TaskID), Description: source.Description}, sourceStore, true)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, rows...)
	}
	return out, nil
}

func (s *service) FindingGroups(ctx context.Context, in dto.FindingQuery) (dto.FindingGroupPage, error) {
	out := dto.FindingGroupPage{Page: findingPage(in.Page, 1, 0), PageSize: findingPage(in.Limit, 10, 100)}
	if err := s.FindingsReady(ctx); err != nil {
		return out, err
	}
	rows, total, count, err := s.findings.ListFindingGroups(findingFilter(in.Filter), out.Page, out.PageSize)
	if err != nil {
		return out, err
	}
	if rows != nil {
		out.Items = make([]dto.FindingGroup, 0, len(rows))
	}
	for _, row := range rows {
		if row.TaskID != nil {
			if status, ok := s.runtime.TaskStatus(i64s(*row.TaskID)); ok {
				row.TaskStatus = status
			}
		}
		out.Items = append(out.Items, dto.FindingGroup(row))
	}
	out.Total, out.FindingTotal = total, count
	return out, nil
}

func (s *service) FindingAssetTree(ctx context.Context, in dto.FindingFilter) (*dto.FindingAssetTree, error) {
	if err := s.FindingsReady(ctx); err != nil {
		return nil, err
	}
	tree, err := s.findings.BuildFindingAssetTree(findingFilter(in))
	if err != nil || tree == nil {
		return nil, err
	}
	out := &dto.FindingAssetTree{FindingTotal: tree.FindingTotal, Truncated: tree.Truncated, DroppedKinds: tree.DroppedKinds}
	if tree.Nodes != nil {
		out.Nodes = make([]dto.FindingAssetNode, 0, len(tree.Nodes))
	}
	for _, n := range tree.Nodes {
		out.Nodes = append(out.Nodes, dto.FindingAssetNode(n))
	}
	return out, nil
}

func (s *service) FindingStats(ctx context.Context) (*dto.FindingStats, error) {
	if err := s.FindingsReady(ctx); err != nil {
		return nil, err
	}
	stats, err := s.statistics.FindingStats()
	if err != nil || stats == nil {
		return nil, err
	}
	out := &dto.FindingStats{Total: stats.Total, Pending: stats.Pending, Critical: stats.Critical, High: stats.High, Medium: stats.Medium, Low: stats.Low, VulnClasses: stats.VulnClasses}
	if stats.Tasks != nil {
		out.Tasks = make([]dto.FindingTaskOption, 0, len(stats.Tasks))
	}
	for _, task := range stats.Tasks {
		out.Tasks = append(out.Tasks, dto.FindingTaskOption(task))
	}
	return out, nil
}

func findingProvenance(task dto.ExplorationTask, owner *int64) (string, bool, bool) {
	if owner == nil {
		return "", false, false
	}
	id, err := strconv.ParseInt(task.ID, 10, 64)
	if err != nil {
		return "", false, false
	}
	if id == *owner {
		return "", false, true
	}
	for _, source := range task.SourceTaskIDs {
		if source == *owner {
			return i64s(source), true, true
		}
	}
	return "", false, false
}

func (s *service) finding(id int64) (*db.DBFinding, error) {
	if id <= 0 {
		return nil, apperrors.New(apperrors.Invalid, "bad finding id")
	}
	if s.findings == nil {
		return nil, apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	row, err := s.findings.GetFinding(id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperrors.New(apperrors.NotFound, "finding not found")
	}
	return row, nil
}

func (s *service) GetFinding(ctx context.Context, id int64, contextTask string) (dto.Finding, error) {
	row, err := s.finding(id)
	if err != nil {
		return dto.Finding{}, err
	}
	out := findingFromDB(row, s.resolveAssetIDs(row.AssetIDs))
	if contextTask = strings.TrimSpace(contextTask); contextTask != "" {
		task, ok := s.runtime.ResolveTask(contextTask)
		if !ok {
			return out, apperrors.New(apperrors.NotFound, "context task not found")
		}
		source, inherited, allowed := findingProvenance(task, row.TaskID)
		if !allowed {
			return out, apperrors.New(apperrors.NotFound, "finding not available in task context")
		}
		out.SourceTaskID, out.Inherited = source, inherited
	}
	return out, nil
}

func (s *service) FindingLineage(ctx context.Context, id int64) (dto.ExplorationGraph, error) {
	out := dto.ExplorationGraph{Nodes: []dto.ExplorationNode{}, Edges: []dto.ExplorationEdge{}}
	row, err := s.finding(id)
	if err != nil {
		return out, err
	}
	if row.TaskID == nil || row.NodeID == nil {
		return out, nil
	}
	store, ok := s.resolve(i64s(*row.TaskID))
	if !ok {
		return out, nil
	}
	nodes, edges, err := store.FindingLineage(*row.NodeID)
	if err != nil {
		return out, err
	}
	out.Nodes, out.Edges = nodeDTOs(nodes), edgeDTOs(edges)
	return out, nil
}

func (s *service) PatchFinding(ctx context.Context, id int64, in dto.FindingPatch) (dto.Finding, error) {
	fail := func(kind apperrors.Kind, message string) (dto.Finding, error) {
		return dto.Finding{}, apperrors.New(kind, message)
	}
	if id <= 0 {
		return fail(apperrors.Invalid, "bad finding id")
	}
	if in.Status == nil && in.Severity == nil && in.Name == nil && in.VulnClass == nil {
		return fail(apperrors.Invalid, "nothing to update: provide status/severity/name/vulnclass")
	}
	if err := s.FindingsReady(ctx); err != nil {
		return dto.Finding{}, err
	}
	// Preserve validation/write order: a later invalid field does not roll back
	// an earlier committed status change or its notification event.
	if in.Status != nil {
		if !db.ValidFindingStatus(*in.Status) {
			return fail(apperrors.Invalid, "bad status: "+*in.Status)
		}
		from, found, notified, err := s.findings.SetFindingStatusWithNotify(ctx, id, *in.Status)
		if err != nil {
			return dto.Finding{}, err
		}
		if !found {
			return fail(apperrors.NotFound, "finding not found")
		}
		if !notified && from != *in.Status {
			log.Printf("[notify] 状态变更事件未登记 finding=%d %s→%s（状态已更新）", id, from, *in.Status)
		}
	}
	if in.Severity != nil {
		if !db.ValidSeverity(*in.Severity) {
			return fail(apperrors.Invalid, "bad severity: "+*in.Severity)
		}
		n, err := s.findings.SetFindingSeverity(id, *in.Severity)
		if err != nil {
			return dto.Finding{}, err
		}
		if n == 0 {
			return fail(apperrors.NotFound, "finding not found")
		}
	}
	if in.Name != nil {
		n, err := s.findings.SetFindingName(id, strings.TrimSpace(*in.Name))
		if err != nil {
			return dto.Finding{}, err
		}
		if n == 0 {
			return fail(apperrors.NotFound, "finding not found")
		}
	}
	if in.VulnClass != nil {
		n, err := s.findings.SetFindingVulnClass(id, strings.TrimSpace(*in.VulnClass))
		if err != nil {
			return dto.Finding{}, err
		}
		if n == 0 {
			return fail(apperrors.NotFound, "finding not found")
		}
	}
	return s.GetFinding(ctx, id, "")
}

func (s *service) DeleteFinding(ctx context.Context, id int64) error {
	if id <= 0 {
		return apperrors.New(apperrors.Invalid, "bad finding id")
	}
	if err := s.FindingsReady(ctx); err != nil {
		return err
	}
	n, err := s.findings.DeleteFinding(id)
	if err != nil {
		return err
	}
	if n == 0 {
		return apperrors.New(apperrors.NotFound, "finding not found")
	}
	return nil
}

func (s *service) FindingRetests(ctx context.Context, id int64) ([]dto.FindingRetest, error) {
	if err := s.FindingsReady(ctx); err != nil {
		return nil, err
	}
	if _, err := s.finding(id); err != nil {
		return nil, err
	}
	rows, err := s.findings.ListFindingRetests(id)
	if err != nil {
		return nil, err
	}
	var out []dto.FindingRetest
	if rows != nil {
		out = make([]dto.FindingRetest, 0, len(rows))
	}
	for _, row := range rows {
		out = append(out, dto.FindingRetest(*row))
	}
	return out, nil
}

func (s *service) ActiveFindingRetests(ctx context.Context) ([]dto.ActiveFindingRetest, error) {
	if err := s.FindingsReady(ctx); err != nil {
		return nil, err
	}
	rows, err := s.findings.ListActiveFindingRetests(ctx)
	if err != nil {
		return nil, err
	}
	var out []dto.ActiveFindingRetest
	if rows != nil {
		out = make([]dto.ActiveFindingRetest, 0, len(rows))
	}
	for _, row := range rows {
		out = append(out, dto.ActiveFindingRetest(row))
	}
	return out, nil
}
