package agent

import (
	"encoding/json"
	"fmt"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/db"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func callReadJSON[T any](t *testing.T, tool actool.CoreTool, input string) T {
	t.Helper()
	result, err := tool.Call(t.Context(), json.RawMessage(input), nil)
	require.NoError(t, err)
	var out T
	require.NoError(t, json.Unmarshal([]byte(result.Flatten()), &out), result.Flatten())
	return out
}

// Keep task and exploration IDs distinct to catch queries sent to the wrong store.
const (
	localTaskID int64 = 11
	localExpID  int64 = 21
)

type overviewStores struct {
	explorations *mockdb.MockExplorationStore
	nodes        *mockdb.MockExplorationNodeStore
	edges        *mockdb.MockExplorationEdgeStore
	assets       *mockdb.MockAssetStore
}

func overviewTools(t *testing.T, sources []db.TaskSource) (*ToolSet, overviewStores) {
	t.Helper()
	s := overviewStores{
		explorations: mockdb.NewMockExplorationStore(t),
		nodes:        mockdb.NewMockExplorationNodeStore(t),
		edges:        mockdb.NewMockExplorationEdgeStore(t),
		assets:       mockdb.NewMockAssetStore(t),
	}
	s.explorations.EXPECT().Root(localExpID).Return("task", "goal", nil).Once()
	s.explorations.EXPECT().DirectSources(localExpID).Return(sources, nil).Once()
	for _, kind := range []string{db.KindGoal, db.KindHint, db.KindIntent, db.KindFact, db.KindFinding} {
		s.nodes.EXPECT().ListByKind(localExpID, kind, mock.Anything).Return(nil, nil).Once()
	}
	s.nodes.EXPECT().Nodes(localExpID, mock.Anything).Return(nil, nil).Once()
	s.nodes.EXPECT().Frontier(localExpID, mock.Anything).Return(nil, nil).Once()
	s.nodes.EXPECT().CountFinishedIntents(localExpID).Return(0, nil).Once()
	s.nodes.EXPECT().CountOpenIntents(localExpID).Return(0, nil).Once()
	s.nodes.EXPECT().ActiveDigests(localExpID).Return(nil, nil).Once()
	s.edges.EXPECT().Edges(localExpID, mock.Anything).Return(nil, nil).Twice()
	s.edges.EXPECT().CoveredMembers(localExpID).Return(nil, nil).Once()
	tools := &ToolSet{
		ts:     &Blackboard{id: localExpID, explorations: s.explorations, nodes: s.nodes, edges: s.edges},
		worker: "planner", taskID: localTaskID, assets: s.assets,
	}
	return tools, s
}

func TestGraphOverviewKeepsAssociatedCompanyScopeCompact(t *testing.T) {
	const domain = "company.example.org"
	for _, enabled := range []bool{true, false} {
		t.Run(fmt.Sprintf("coverage=%t", enabled), func(t *testing.T) {
			tools, s := overviewTools(t, nil)
			s.assets.EXPECT().CoverageEnabled(localTaskID).Return(enabled).Once()
			tools.bindTask(localTaskID)
			require.Equal(t, !enabled, tools.CoverageDisabled())
			if enabled {
				s.assets.EXPECT().TaskCoverageWithSources(localTaskID).Return(&db.Coverage{Denominator: 1}, nil).Once()
			}
			s.assets.EXPECT().HostsByTaskWithSources(localTaskID).Return([]string{domain}, nil).Once()
			coverage := tools.graphOverviewData()["coverage"].(map[string]any)
			require.NotContains(t, coverage, "scope")
			require.Equal(t, 1, coverage["host_count"])
			if enabled {
				require.Equal(t, 1, coverage["denominator"])
			} else {
				require.NotContains(t, coverage, "denominator")
			}

			anchors := []int64{31}
			gate := mockcomponent.NewMockAssetIntercept(t)
			tools.assetIntercept = gate
			gate.EXPECT().CheckAssetsIntercept(mock.Anything, localTaskID, anchors).Return(nil, nil).Once()
			payload := map[string]any{"summary": "company asset", "asset_ids": anchors}
			s.nodes.EXPECT().AddIntent(localExpID, payload, 5, anchors, "planner").Return(41, nil).Once()
			s.nodes.EXPECT().OriginFactID(localExpID).Return(0, nil).Once()
			id, err := tools.addOneIntent(intentItem{Summary: "company asset", AssetIDs: []json.RawMessage{json.RawMessage("31")}})
			require.NoError(t, err)
			require.EqualValues(t, 41, id)
		})
	}
}

func TestListAssetsKeepsTaskScopeForCompanyQueries(t *testing.T) {
	assets := mockdb.NewMockAssetStore(t)
	tools := &ToolSet{ts: &Blackboard{id: localExpID}, worker: "planner"}
	tools.SetTaskID(localTaskID)
	tools.assets = assets
	const domain = "company.example.org"
	assets.EXPECT().ListUntestedAssetsWithSources(localTaskID, "root_domain", 10, 0).
		Return([]db.CoverageAsset{{ID: 31, Type: "root_domain", Label: domain}}, 1, nil).Once()
	type assetPage struct {
		Assets []struct{ Label, Domain string }
	}
	backlog := callReadJSON[assetPage](t, tools.listUntestedAssets(), `{"type":"root_domain","page":1,"page_size":10}`)
	require.Len(t, backlog.Assets, 1)
	require.Equal(t, domain, backlog.Assets[0].Label)
	for _, dsl := range []string{"task_id==11", "company_id==51"} {
		assets.EXPECT().QueryDSLInScope(dsl, "root_domain", localTaskID, 10, 0).
			Return([]*db.Asset{{ID: 31, Type: "root_domain", Domain: domain}}, nil).Once()
		out := callReadJSON[assetPage](t, tools.listAssets(), fmt.Sprintf(`{"dsl":%q,"type":"root_domain","limit":10}`, dsl))
		require.Len(t, out.Assets, 1)
		require.Equal(t, domain, out.Assets[0].Domain)
	}
}

func TestBlackboardToolsReadDirectSources(t *testing.T) {
	const sourceTask, sourceExp int64 = 12, 22
	tools, s := overviewTools(t, []db.TaskSource{{TaskID: sourceTask, ExplorationID: sourceExp}})
	activity := mockdb.NewMockExplorationActivityStore(t)
	tools.ts.activity = activity
	scopes := mockdb.NewMockTaskScopeStore(t)
	tools.scopes = scopes
	scopes.EXPECT().List(mock.Anything, sourceTask).Return(nil, nil).Once()
	s.assets.EXPECT().TaskCoverage(sourceTask, sourceExp).Return(&db.Coverage{}, nil).Once()
	s.assets.EXPECT().TaskCoverageWithSources(localTaskID).Return(&db.Coverage{}, nil).Once()
	s.assets.EXPECT().HostsByTaskWithSources(localTaskID).Return([]string{"source.example.org"}, nil).Once()
	s.edges.EXPECT().CoveredMembers(sourceExp).Return(nil, nil).Once()
	s.edges.EXPECT().Edges(sourceExp, 5000).Return([]db.Edge{{From: 32, To: 33, Rel: db.RelYields}}, nil).Once()
	s.nodes.EXPECT().Stats(sourceExp).Return(map[string]int{db.KindFact: 1, db.KindFinding: 1}, nil).Once()
	s.nodes.EXPECT().ActiveDigests(sourceExp).Return(nil, nil).Once()
	s.nodes.EXPECT().ListByKind(sourceExp, db.KindGoal, relatedOverviewMaxGoalsPerSource).Return(nil, nil).Once()
	s.nodes.EXPECT().ListByKind(sourceExp, db.KindHint, relatedOverviewMaxHintsPerSource).Return(nil, nil).Once()
	s.nodes.EXPECT().ListByKind(sourceExp, db.KindFact, relatedOverviewMaxFactsPerSource).
		Return([]*db.Node{{ID: 31, Kind: db.KindFact, Payload: json.RawMessage(`{"summary":"shared fact"}`)}}, nil).Once()
	s.nodes.EXPECT().ListByKind(sourceExp, db.KindFinding, relatedOverviewMaxFindingsPerTask).
		Return([]*db.Node{{ID: 33, Kind: db.KindFinding, Payload: json.RawMessage(`{"summary":"shared finding"}`)}}, nil).Once()

	// The first page contains only active work. The older completed result must still appear.
	live := []*db.Node{{ID: 90, Kind: db.KindIntent, State: "running"}}
	done := &db.Node{ID: 32, Kind: db.KindIntent, State: "done", Payload: json.RawMessage(`{"summary":"shared work"}`)}
	s.nodes.EXPECT().ListByKind(sourceExp, db.KindIntent, 300).Return(live, nil).Once()
	s.nodes.EXPECT().ListByKindPage(sourceExp, db.KindIntent, int64(0), 300).Return(live, true, nil).Once()
	s.nodes.EXPECT().ListByKindPage(sourceExp, db.KindIntent, int64(90), 300).Return([]*db.Node{done}, false, nil).Once()
	activity.EXPECT().ActivityPageForTerminalIntent(sourceExp, done.ID, int64(0), 20).
		Return([]db.Activity{{Kind: "result", Summary: "shared trace marker"}}, false, nil).Once()

	overview := tools.graphOverviewData()
	related := overview["related_tasks"].([]map[string]any)
	require.Len(t, related, 1)
	item := related[0]
	require.Equal(t, sourceTask, item["source_task_id"])
	require.Equal(t, true, item["inherited"])
	require.EqualValues(t, 31, item["recent_facts"].([]map[string]any)[0]["id"])
	require.EqualValues(t, 33, item["recent_findings"].([]map[string]any)[0]["id"])
	results := item["recent_intent_results"].([]map[string]any)
	require.Len(t, results, 1)
	require.Equal(t, done.ID, results[0]["id"])
	require.Equal(t, "shared trace marker", results[0]["result_summary"])
	require.Equal(t, 1, overview["coverage"].(map[string]any)["host_count"])
}

type inheritedRow struct {
	ID           int64
	Inherited    bool
	SourceTaskID int64 `json:"source_task_id"`
	TaskID       int64 `json:"task_id"`
	IntentID     int64 `json:"intent_id"`
	StepID       int64 `json:"step_id"`
}

func TestBlackboardInheritedNodesAreReadOnly(t *testing.T) {
	nodes := mockdb.NewMockExplorationNodeStore(t)
	edges := mockdb.NewMockExplorationEdgeStore(t)
	explorations := mockdb.NewMockExplorationStore(t)
	tools := &ToolSet{ts: &Blackboard{id: localExpID, nodes: nodes, edges: edges, explorations: explorations}, worker: "worker"}
	tools.SetTaskID(localTaskID)
	fact := &db.Node{ID: 31, Kind: db.KindFact, SourceTaskID: 12, Inherited: true}
	finding := &db.Node{ID: 33, Kind: db.KindFinding, SourceTaskID: 12, Inherited: true}
	nodes.EXPECT().GetNodeWithSources(localExpID, fact.ID).Return(fact, nil).Twice()
	nodes.EXPECT().AddIntent(localExpID, map[string]any{"summary": "local work"}, 5, []int64(nil), "planner").Return(44, nil).Once()
	edges.EXPECT().Link(localExpID, fact.ID, db.RelDerivedFrom, int64(44)).Return(nil).Once()
	id, err := tools.addOneIntent(intentItem{Summary: "local work", ParentIDs: []json.RawMessage{json.RawMessage("31")}})
	require.NoError(t, err)
	require.EqualValues(t, 44, id)
	nodes.EXPECT().GetNode(localExpID, int64(32)).Return(nil, nil).Once()
	_, err = tools.recordOneFact(factItem{Summary: "invalid attachment", IntentID: json.RawMessage("32")}, 32)
	require.ErrorContains(t, err, "关联任务意图只读")
	nodes.AssertNumberOfCalls(t, "AddNode", 0)

	nodes.EXPECT().ListByKindPageWithSources(localExpID, db.KindFact, int64(0), factsPageSize, "").Return([]*db.Node{fact}, false, 1, nil).Once()
	facts := callReadJSON[struct{ Facts []inheritedRow }](t, tools.listFacts(), `{}`).Facts
	require.Equal(t, []inheritedRow{{ID: fact.ID, Inherited: true, SourceTaskID: fact.SourceTaskID}}, facts)

	nodes.EXPECT().ListByKindWithSources(localExpID, db.KindFinding, 500).Return([]*db.Node{finding}, nil).Once()
	explorations.EXPECT().PopulateFindingTrafficIDs([]*db.Node{finding}).Return(nil).Once()
	edges.EXPECT().FindingIntentsWithSources(localExpID).Return(map[int64]int64{33: 32}, nil).Once()
	findings := callReadJSON[[]inheritedRow](t, tools.listFindings(), `{}`)
	require.Len(t, findings, 1)
	require.True(t, findings[0].Inherited)
	require.Equal(t, finding.SourceTaskID, findings[0].TaskID)
	require.EqualValues(t, 32, findings[0].IntentID)

	explorations.EXPECT().PopulateFindingTrafficIDs([]*db.Node{fact}).Return(nil).Once()
	detail := callReadJSON[inheritedRow](t, tools.nodeDetail(), `{"id":31}`)
	require.True(t, detail.Inherited)
	require.Equal(t, fact.SourceTaskID, detail.SourceTaskID)
}

func TestBlackboardInheritedActivity(t *testing.T) {
	nodes := mockdb.NewMockExplorationNodeStore(t)
	activity := mockdb.NewMockExplorationActivityStore(t)
	tools := &ToolSet{ts: &Blackboard{id: localExpID, nodes: nodes, activity: activity}, worker: "worker"}
	intent := &db.Node{ID: 32, Kind: db.KindIntent, SourceTaskID: 12, Inherited: true}
	steps := []db.Activity{{ID: 51, NodeID: &intent.ID, Kind: "result", Summary: "shared trace marker", Inherited: true, SourceTaskID: 12}}
	nodes.EXPECT().GetNodeWithSources(localExpID, intent.ID).Return(intent, nil).Twice()
	activity.EXPECT().ActivityTraceWithSources(localExpID, intent.ID, 0).Return(steps, nil).Once()
	activity.EXPECT().ActivityListWithSources(localExpID, intent.ID, int64(0), 1000).Return(steps, 51, nil).Once()
	activity.EXPECT().ActivityDetailWithSources(localExpID, int64(51)).Return("shared trace full detail", nil).Once()
	activity.EXPECT().ActivityTraceSearchAllWithSources(localExpID, int64(0), "shared trace marker", 0).Return(steps, nil).Once()
	const input = `{"intent_id":32}`
	trace := callReadJSON[struct {
		inheritedRow
		Steps []inheritedRow
	}](t, tools.getWorkerTrace(), input)
	require.True(t, trace.Inherited)
	require.Equal(t, intent.SourceTaskID, trace.SourceTaskID)
	require.Len(t, trace.Steps, 1)
	require.EqualValues(t, 51, trace.Steps[0].StepID)
	output := callReadJSON[struct {
		inheritedRow
		FinalText string `json:"final_text"`
	}](t, tools.getWorkerOutput(), input)
	require.True(t, output.Inherited)
	require.Equal(t, "shared trace full detail", output.FinalText)
	hits := callReadJSON[struct{ Hits []inheritedRow }](t, tools.searchAllWorkerTraces(), `{"q":"shared trace marker"}`).Hits
	require.Len(t, hits, 1)
	require.True(t, hits[0].Inherited)
	require.Equal(t, intent.SourceTaskID, hits[0].SourceTaskID)
}

func TestGetWorkerTraceStepIDsDegradeGracefully(t *testing.T) {
	nodes := mockdb.NewMockExplorationNodeStore(t)
	activity := mockdb.NewMockExplorationActivityStore(t)
	tools := &ToolSet{ts: &Blackboard{id: localExpID, nodes: nodes, activity: activity}, worker: "worker"}
	intent := &db.Node{ID: 32, Kind: db.KindIntent}
	nodes.EXPECT().GetNodeWithSources(localExpID, intent.ID).Return(intent, nil).Twice()
	ids := []int64{8, 4, 9, 7, 3}
	var rows []db.Activity
	for _, id := range ids {
		rows = append(rows, db.Activity{ID: id, NodeID: &intent.ID, Kind: "result"})
	}
	activity.EXPECT().ActivityByIDsWithSources(localExpID, ids).Return(rows, nil).Once()
	activity.EXPECT().ActivityByIDsWithSources(localExpID, ids[:3]).Return(rows[:3], nil).Once()

	result := callReadJSON[map[string]any](t, tools.getWorkerTrace(), `{"intent_id":32,"step_ids":[8,8,0,4,9,7,3,6]}`)
	require.Equal(t, []any{8.0, 4.0, 9.0, 7.0, 3.0}, result["returned_step_ids"])
	require.Equal(t, []any{6.0}, result["omitted_step_ids"])
	require.NotEmpty(t, result["notice"])
	require.Len(t, result["steps"], 5)
	ok := callReadJSON[map[string]any](t, tools.getWorkerTrace(), `{"intent_id":32,"step_ids":[8,4,9]}`)
	require.NotContains(t, ok, "notice")
	require.NotContains(t, ok, "omitted_step_ids")
	require.Len(t, ok["steps"], 3)
}

func TestAddOneIntentRejectsBeforeCreatingNode(t *testing.T) {
	gate := mockcomponent.NewMockAssetIntercept(t)
	tools := &ToolSet{assetIntercept: gate, taskID: localTaskID, ts: &Blackboard{nodes: mockdb.NewMockExplorationNodeStore(t)}}
	item := intentItem{Summary: "check", AssetIDs: []json.RawMessage{json.RawMessage("31")}}
	gate.EXPECT().CheckAssetsIntercept(mock.Anything, localTaskID, []int64{31}).Return([]string{"blocked"}, nil).Once()
	id, err := tools.addOneIntent(item)
	require.Zero(t, id)
	require.EqualError(t, err, "意图「check」绑定的资产未通过测试范围校验，请停止对相关资产进行测试：\n - blocked")

	failure := fmt.Errorf("read failed")
	gate.EXPECT().CheckAssetsIntercept(mock.Anything, localTaskID, []int64{31}).Return(nil, failure).Once()
	id, err = tools.addOneIntent(item)
	require.Zero(t, id)
	require.ErrorIs(t, err, failure)
	require.EqualError(t, err, "资产拦截校验失败：read failed")
}
