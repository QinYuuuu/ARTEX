// Package exploration owns exploration queries, session and finding operations,
// and result assembly.
package exploration

import (
	"context"
	"fmt"
	"log"
	"sort"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/conversation"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/explorationruntime"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// conversationStarter owns background turn state. The exploration component
// only asks it to run the already-created retest conversation.
type conversationStarter interface {
	StartTurn(dto.Conversation, dto.ConversationTurn)
}

type service struct {
	findings        db.FindingStore
	retests         db.FindingRetestStore
	trafficBindings db.FindingTrafficBindingStore
	agents          db.AgentStore
	tools           db.ToolStore
	statistics      db.StatisticsStore
	archives        db.TaskArchiveStore
	evidence        evidenceStore
	bindingEvidence func() (evidenceBinder, error)
	downloads       explorationruntime.Downloads
	registry        taskruntime.TaskRegistry
	queries         taskruntime.TaskReader
	activities      explorationruntime.Stream
	ctx             context.Context
	chat            explorationruntime.ChatAvailability
	conversations   conversationStarter
	store           func(int64) db.ExplorationStore
	nodes           func(int64) db.ExplorationNodeStore
	edges           func(int64) db.ExplorationEdgeStore
	anchors         func(int64) db.ExplorationAnchorStore
	activity        func(int64) db.ExplorationActivityStore
	sessions        func(int64) db.MainSessionStore
	assets          interface {
		GetByIDs([]int64) ([]*db.Asset, error)
	}
}

func New(cfg *config.Config, dataDir string) (component.Exploration, error) {
	queries, err := taskruntime.LookupQueries(cfg)
	if err != nil {
		return nil, err
	}
	runtime, err := explorationruntime.Lookup(cfg)
	if err != nil {
		return nil, err
	}
	conversations, err := conversation.New(cfg)
	if err != nil {
		return nil, fmt.Errorf("create exploration component: %w", err)
	}
	evidence, err := newFindingEvidence(cfg, dataDir)
	if err != nil {
		return nil, err
	}
	s := &service{
		findings:        db.NewFindingStore(),
		retests:         db.NewFindingRetestStore(),
		trafficBindings: db.NewFindingTrafficBindingStore(),
		agents:          db.NewAgentStore(),
		tools:           db.NewToolStore(),
		downloads:       explorationruntime.Get(),
		evidence:        evidence,
		registry:        queries.Registry(),
		queries:         queries,
		activities:      runtime.Activities,
		ctx:             runtime.Context,
		chat:            runtime.Chat,
		conversations:   conversations,
		store:           db.NewExplorationStore,
		nodes:           db.NewExplorationNodeStore,
		edges:           db.NewExplorationEdgeStore,
		anchors:         db.NewExplorationAnchorStore,
		activity:        db.NewExplorationActivityStore,
		sessions:        db.NewMainSessionStore,
	}
	s.bindingEvidence = func() (evidenceBinder, error) { return evidence, nil }
	if s.findings != nil {
		s.statistics = db.NewStatisticsStore()
		s.archives = db.NewTaskArchiveStore()
		s.assets = db.NewAssetStore()
	}
	return s, nil
}

func (s *service) resolve(id string) (int64, bool) {
	task, ok := s.registry.ResolveExplorationTask(id)
	return task.ExplorationID, ok
}

func (s *service) Frontier(ctx context.Context, task string, limit int) ([]dto.ExplorationNode, error) {
	expID, ok := s.resolve(task)
	if !ok {
		return []dto.ExplorationNode{}, nil
	}
	nodes, _ := s.nodes(expID).Frontier(limit) // Preserve the legacy best-effort endpoint.
	return nodeDTOs(nodes), nil
}

func (s *service) Intents(ctx context.Context, in dto.ExplorationIntentQuery) (dto.ExplorationIntentPage, error) {
	out := dto.ExplorationIntentPage{Items: []dto.ExplorationNode{}}
	expID, ok := s.resolve(in.Task)
	if !ok {
		return out, nil
	}
	limit := min(in.Limit, 500)
	if !in.Paged {
		nodes, err := s.nodes(expID).ListByKind(db.KindIntent, limit)
		if err != nil {
			return out, err
		}
		out.Items = nodeDTOs(nodes)
		return out, nil
	}
	out.Paged = true
	nodes, more, err := taskIntentHistoryPage(s.nodes(expID), in.Before, limit, false, 0)
	if err != nil {
		return out, err
	}
	sources, err := s.store(expID).DirectSources()
	if err != nil {
		return out, err
	}
	for _, source := range sources {
		sourceStore := s.nodes(source.ExplorationID)
		rows, sourceMore, err := taskIntentHistoryPage(sourceStore, in.Before, limit, true, source.TaskID)
		if err != nil {
			return out, err
		}
		nodes = append(nodes, rows...)
		more = more || sourceMore
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID > nodes[j].ID })
	if len(nodes) > limit {
		nodes = nodes[:limit]
		more = true
	}
	out.Items, out.HasMore = nodeDTOs(nodes), more
	return out, nil
}

func (s *service) Graph(ctx context.Context, task string) (dto.ExplorationGraph, error) {
	out := dto.ExplorationGraph{Nodes: []dto.ExplorationNode{}, Edges: []dto.ExplorationEdge{}}
	expID, ok := s.resolve(task)
	if !ok {
		return out, nil
	}
	nodes, err := s.nodes(expID).Nodes(2000)
	if err != nil {
		return out, err
	}
	edges, err := s.edges(expID).Edges(5000)
	if err != nil {
		return out, err
	}
	sources, err := s.store(expID).DirectSources()
	if err != nil {
		return out, err
	}
	for _, source := range sources {
		sourceStore := s.nodes(source.ExplorationID)
		ns, err := sourceStore.Nodes(2000)
		if err != nil {
			return out, err
		}
		es, err := s.edges(source.ExplorationID).Edges(5000)
		if err != nil {
			return out, err
		}
		ns, es = inheritedGraphSnapshot(ns, es, source.TaskID)
		nodes = append(nodes, ns...)
		edges = append(edges, es...)
	}
	out.Nodes, out.Edges = nodeDTOs(nodes), edgeDTOs(edges)
	return out, nil
}

func (s *service) Nodes(ctx context.Context, in dto.ExplorationNodeQuery) (dto.ExplorationNodePage, error) {
	out := dto.ExplorationNodePage{Items: []dto.ExplorationNode{}, Edges: []dto.ExplorationEdge{}, Refs: map[string]dto.ExplorationNode{}, Page: in.Page, Size: in.Size}
	expID, ok := s.resolve(in.Task)
	if !ok {
		return out, nil
	}
	store := s.nodes(expID)
	nodes, total, err := store.NodesPage(db.NodeFilter{Kinds: in.Kinds, States: in.States, Query: in.Query, Asc: in.Asc}, in.Page, in.Size)
	if err != nil {
		return out, err
	}
	ids := make([]int64, 0, len(nodes))
	onPage := map[int64]bool{}
	for _, n := range nodes {
		ids = append(ids, n.ID)
		onPage[n.ID] = true
	}
	edges, err := s.edges(expID).EdgesTouching(ids)
	if err != nil {
		return out, err
	}
	neighbourSet := map[int64]bool{}
	for _, e := range edges {
		if !onPage[e.From] {
			neighbourSet[e.From] = true
		}
		if !onPage[e.To] {
			neighbourSet[e.To] = true
		}
	}
	neighbourIDs := make([]int64, 0, len(neighbourSet))
	for id := range neighbourSet {
		neighbourIDs = append(neighbourIDs, id)
	}
	neighbours, err := store.NodesByIDs(neighbourIDs)
	if err != nil {
		return out, err
	}
	for _, n := range neighbours {
		out.Refs[i64s(n.ID)] = nodeDTO(n)
	}
	assets := s.nodeAssets(s.anchors(expID), append(ids, neighbourIDs...))
	out.Items, out.Total, out.Edges, out.Assets = nodeDTOs(nodes), total, edgeDTOs(edges), &assets
	return out, nil
}

func (s *service) nodeAssets(store db.ExplorationAnchorStore, ids []int64) map[string][]dto.ExplorationAsset {
	out := map[string][]dto.ExplorationAsset{}
	anchors, err := store.NodeAssets(ids)
	if err != nil {
		log.Printf("[broadcast] node assets: %v", err)
		return out
	}
	var flat []int64
	for _, ids := range anchors {
		flat = append(flat, ids...)
	}
	assets := s.resolveAssetIDs(flat)
	for nodeID, ids := range anchors {
		if values := assetDTOs(ids, assets); len(values) > 0 {
			out[i64s(nodeID)] = values
		}
	}
	return out
}

func (s *service) Tokens(ctx context.Context, task string) (dto.ExplorationTokens, error) {
	out := dto.ExplorationTokens{Workers: []dto.ExplorationWorkerTokens{}, Sessions: []dto.ExplorationSessionTokens{}}
	expID, ok := s.resolve(task)
	if !ok {
		return out, nil
	}
	store := s.activity(expID)
	workers, err := store.TokenStatsByWorker()
	if err != nil {
		return out, err
	}
	sessions, err := store.TokenStatsBySession()
	if err != nil {
		return out, err
	}
	total, err := store.TokenTotal()
	if err != nil {
		return out, err
	}
	for _, row := range workers {
		out.Workers = append(out.Workers, dto.ExplorationWorkerTokens(row))
	}
	for _, row := range sessions {
		out.Sessions = append(out.Sessions, dto.ExplorationSessionTokens(row))
	}
	out.Total = tokenTotalDTO(total)
	return out, nil
}

func (s *service) MainSessions(ctx context.Context, task string) (dto.ExplorationMainSessions, error) {
	out := dto.ExplorationMainSessions{}
	expID, ok := s.resolve(task)
	if !ok {
		return out, apperrors.New(apperrors.NotFound, "task not found")
	}
	rows, err := s.sessions(expID).ListMainSessions()
	if err != nil {
		return out, err
	}
	if rows != nil {
		out.Sessions = make([]dto.ExplorationMainSession, 0, len(rows))
	}
	for _, row := range rows {
		out.Sessions = append(out.Sessions, dto.ExplorationMainSession(row))
	}
	if len(rows) > 0 {
		out.Current = rows[0].Seq
	}
	return out, nil
}
