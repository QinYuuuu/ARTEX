package exploration

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mockfinding "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/file/finding"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	convruntime "github.com/Autumn-27/artex/internal/runtime/conversation"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestFindingPaginationAndFilters(t *testing.T) {
	for _, tc := range []struct{ value, fallback, upper, want int }{{0, 20, 200, 20}, {-1, 1, 0, 1}, {500, 10, 100, 100}, {25, 10, 100, 25}} {
		require.Equal(t, tc.want, findingPage(tc.value, tc.fallback, tc.upper))
	}
	store := mockdb.NewMockFindingStore(t)
	s := &service{findings: store}
	filter := dto.FindingFilter{Severity: "all", Status: "confirmed", VulnClass: "all", TaskID: "all", AssetScope: " a:7 ", Query: "test", Sort: "time"}
	store.EXPECT().ListFindingsPage(db.FindingFilter{Status: "confirmed", AssetScope: "a:7", Query: "test", Sort: "time"}, 1, 200).Return([]*db.DBFinding{}, 0, nil).Once()
	out, err := s.Findings(t.Context(), dto.FindingQuery{Paged: true, Page: -1, Limit: 500, Filter: filter})
	require.NoError(t, err)
	require.True(t, out.Paged)
	require.Equal(t, 200, out.PageSize)
	require.NotNil(t, out.Items)
	store.EXPECT().ListFindings(500).Return(nil, errors.New("legacy best effort")).Once()
	out, err = s.Findings(t.Context(), dto.FindingQuery{})
	require.NoError(t, err)
	require.False(t, out.Paged)
	require.NotNil(t, out.Items)
}

func TestFindingTaskListPreservesOwnersAndMetadataFailure(t *testing.T) {
	store := mockdb.NewMockFindingStore(t)
	s := testService(t)
	nodes := mockdb.NewMockExplorationNodeStore(t)
	s.nodes = nodes
	root := mockdb.NewMockExplorationStore(t)
	s.store = root

	s.findings = store
	nodes.EXPECT().ListByKind(int64(2), db.KindFinding, 200).Return([]*db.Node{{ID: 10, Payload: json.RawMessage(`{"severity":"low","summary":"local"}`)}}, nil).Once()
	store.EXPECT().FindingMetaByNodeID(int64(1)).Return(map[int64]db.FindingMeta{10: {ID: 100, Status: "confirmed", TrafficCount: 2}}, nil).Once()
	root.EXPECT().DirectSources(int64(2)).Return([]db.TaskSource{{TaskID: 3, ExplorationID: 103, Description: "source"}}, nil).Once()
	nodes.EXPECT().ListByKind(int64(103), db.KindFinding, 200).Return([]*db.Node{{ID: 11}}, nil).Once()
	store.EXPECT().FindingMetaByNodeID(int64(3)).Return(nil, errors.New("metadata unavailable")).Once()
	out, err := s.Findings(t.Context(), dto.FindingQuery{Task: "active", Paged: true})
	require.NoError(t, err)
	require.False(t, out.Paged)
	require.Len(t, out.Items, 2)
	require.Equal(t, "current", out.Items[0].TaskDescription)
	require.Equal(t, "100", out.Items[0].FindingID)
	require.Equal(t, "confirmed", out.Items[0].Status)
	require.Equal(t, 2, out.Items[0].TrafficCount)
	require.Equal(t, "3", out.Items[1].TaskID)
	require.Equal(t, "source", out.Items[1].TaskDescription)
	require.True(t, out.Items[1].Inherited)
	require.Equal(t, "pending", out.Items[1].Status)
	require.Empty(t, out.Items[1].FindingID)
}

func TestFindingContextPermissionsAndTrafficSummaries(t *testing.T) {
	store := mockdb.NewMockFindingStore(t)
	owner := int64(7)
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().ResolveExplorationTask("active").Return(dto.ExplorationTask{ID: "1", SourceTaskIDs: []int64{7}}, true).Times(3)
	s := &service{findings: store, registry: registry}
	store.EXPECT().GetFinding(int64(9)).Return(&db.DBFinding{ID: 9, TaskID: &owner}, nil).Times(3)
	out, err := s.GetFinding(t.Context(), 9, "  active  ")
	require.NoError(t, err)
	require.True(t, out.Inherited)
	require.Equal(t, "7", out.SourceTaskID)
	require.NoError(t, s.FindingTrafficAccess(t.Context(), 9, "active", false))
	err = s.FindingTrafficAccess(t.Context(), 9, "active", true)
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Forbidden, app.Kind)
	bindings := []db.FindingTrafficBinding{{ID: 4, Snapshot: db.TrafficEvidenceSnapshot{ReqHead: "request secret", RespHead: "response secret", RespHash: "hash"}}}
	trafficStore := mockdb.NewMockFindingTrafficBindingStore(t)
	s.trafficBindings = trafficStore
	trafficStore.EXPECT().GetFindingTraffic(t.Context(), int64(9)).Return(&db.FindingTraffic{FindingID: 9, Version: 2, Bindings: bindings}, nil).Once()
	summary, err := s.FindingTraffic(t.Context(), 9)
	require.NoError(t, err)
	require.Empty(t, summary.Bindings[0].Snapshot.ReqHead)
	require.Empty(t, summary.Bindings[0].Snapshot.RespHead)
	require.Equal(t, "hash", summary.Bindings[0].Snapshot.RespHash)
	require.Equal(t, "request secret", bindings[0].Snapshot.ReqHead, "summary must not mutate the stored snapshot")
}

func TestBindFindingTraffic(t *testing.T) {
	ctx := t.Context()
	capture := mockruntime.NewMockEvidence(t)
	s := &service{capture: capture}
	refs := []dto.TrafficRef{{TrafficID: "exchange", Role: "supporting", Note: "reproduction"}}

	_, err := s.BindFindingTraffic(ctx, 9, nil)
	require.Equal(t, apperrors.New(apperrors.Invalid, "请选择流量"), err)

	capture.EXPECT().Bind(ctx, int64(9), refs).Return(nil, db.ErrEvidenceConflict).Once()
	_, err = s.BindFindingTraffic(ctx, 9, refs)
	require.Equal(t, apperrors.New(apperrors.Conflict, db.ErrEvidenceConflict.Error()), err)

	binding := dto.FindingTrafficBinding{ID: 4, Snapshot: dto.TrafficEvidenceSnapshot{
		ReqHead: "request secret", RespHead: "response secret", RespHash: "hash",
	}}
	traffic := &dto.FindingTraffic{FindingID: 9, Version: 2, Bindings: []dto.FindingTrafficBinding{binding}}
	capture.EXPECT().Bind(ctx, int64(9), refs).Return(traffic, nil).Once()
	out, err := s.BindFindingTraffic(ctx, 9, refs)
	require.NoError(t, err)
	require.Equal(t, dto.FindingTraffic{FindingID: 9, Version: 2, Bindings: []dto.FindingTrafficBinding{
		{ID: 4, Snapshot: dto.TrafficEvidenceSnapshot{RespHash: "hash"}},
	}}, out)
	require.Equal(t, binding, traffic.Bindings[0])
}

func TestFindingGroupsUseLiveStatusAndStatisticsIncludeArchives(t *testing.T) {
	store := mockdb.NewMockFindingStore(t)
	stats := mockdb.NewMockStatisticsStore(t)
	archives := mockdb.NewMockTaskArchiveStore(t)
	archives.EXPECT().ArchivedTaskAggregates().Return(nil, nil).Once()
	id, unloaded := int64(1), int64(2)
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().TaskStatus("1").Return("running", true).Once()
	registry.EXPECT().TaskStatus("2").Return("", false).Once()
	s := &service{findings: store, statistics: stats, archives: archives, registry: registry}
	store.EXPECT().ListFindingGroups(db.FindingFilter{}, 1, 10).Return([]db.FindingGroup{
		{TaskID: &id, TaskStatus: "paused"},
		{TaskID: nil, TaskStatus: "deleted"},
		{TaskID: &unloaded, TaskStatus: "done"},
	}, 3, 5, nil).Once()
	out, err := s.FindingGroups(t.Context(), dto.FindingQuery{Page: -1, Limit: 0})
	require.NoError(t, err)
	require.Equal(t, "running", out.Items[0].TaskStatus)
	require.Equal(t, "deleted", out.Items[1].TaskStatus)
	require.Equal(t, "done", out.Items[2].TaskStatus)
	require.Equal(t, 5, out.FindingTotal)
	stats.EXPECT().FindingStats().Return(&db.FindingStats{Total: 9, VulnClasses: []string{"class"}, Tasks: []db.FindingTaskOption{{ID: 1, Count: 9}}}, nil).Once()
	total, err := s.FindingStats(t.Context())
	require.NoError(t, err)
	require.Equal(t, 9, total.Total)
	require.Equal(t, 9, total.Tasks[0].Count)
}

func TestFindingPatchKeepsCommitOrder(t *testing.T) {
	store := mockdb.NewMockFindingStore(t)
	s := &service{findings: store}
	status, bad := "confirmed", "invalid"
	store.EXPECT().SetFindingStatusWithNotify(t.Context(), int64(9), status).Return("pending", true, true, nil).Once()
	_, err := s.PatchFinding(t.Context(), 9, dto.FindingPatch{Status: &status, Severity: &bad})
	require.ErrorContains(t, err, "bad severity")
	severity, name, kind := "high", " new name ", " category "
	first := store.EXPECT().SetFindingSeverity(int64(9), "high").Return(int64(1), nil).Once()
	second := store.EXPECT().SetFindingName(int64(9), "new name").Return(int64(1), nil).Once()
	second.NotBefore(first)
	third := store.EXPECT().SetFindingVulnClass(int64(9), "category").Return(int64(1), nil).Once()
	third.NotBefore(second)
	fourth := store.EXPECT().GetFinding(int64(9)).Return(&db.DBFinding{ID: 9, Name: "new name", VulnClass: "category", Severity: "high"}, nil).Once()
	fourth.NotBefore(third)
	out, err := s.PatchFinding(t.Context(), 9, dto.FindingPatch{Severity: &severity, Name: &name, VulnClass: &kind})
	require.NoError(t, err)
	require.Equal(t, "9", out.FindingID)
	require.Equal(t, "new name", out.Name)
}

func TestFindingLineageDetachedAndDeleteMissing(t *testing.T) {
	store := mockdb.NewMockFindingStore(t)
	s := &service{findings: store}
	store.EXPECT().GetFinding(int64(1)).Return(&db.DBFinding{ID: 1}, nil).Once()
	out, err := s.FindingLineage(t.Context(), 1)
	require.NoError(t, err)
	require.NotNil(t, out.Nodes)
	require.NotNil(t, out.Edges)
	store.EXPECT().DeleteFinding(int64(1)).Return(int64(0), nil).Once()
	require.ErrorContains(t, s.DeleteFinding(t.Context(), 1), "finding not found")
}

func TestFindingEvidenceErrorCategories(t *testing.T) {
	for _, tc := range []struct {
		err  error
		kind apperrors.Kind
	}{{db.ErrEvidenceConflict, apperrors.Conflict}, {db.ErrTaskArchiveState, apperrors.Conflict}, {db.ErrFindingNotFound, apperrors.NotFound}, {db.ErrEvidenceNotFound, apperrors.NotFound}, {errors.New("bad evidence"), apperrors.Unprocessable}} {
		var app *apperrors.Error
		require.ErrorAs(t, evidenceError(tc.err), &app)
		require.Equal(t, tc.kind, app.Kind)
		require.Equal(t, tc.err.Error(), app.Message)
	}
}

func TestInheritedFindingDTOProvenance(t *testing.T) {
	createdAt := time.Date(2026, time.August, 19, 12, 0, 0, 0, time.UTC)
	node := &db.Node{
		ID:           41,
		Kind:         db.KindFinding,
		Payload:      json.RawMessage(`{"vulnclass":"xss","severity":"high","summary":"source finding"}`),
		State:        "confirmed",
		CreatedAt:    createdAt,
		SourceTaskID: 7,
		Inherited:    true,
	}

	nodeDTO := nodeDTO(node)
	if !nodeDTO.Inherited || nodeDTO.SourceTaskID != "7" {
		t.Fatalf("node provenance lost: %+v", nodeDTO)
	}
	finding := findingDTOsForOwner("7", "source", []*db.Node{node}, nil, nil)
	if len(finding) != 1 || !finding[0].Inherited || finding[0].SourceTaskID != "7" || finding[0].TaskID != "7" {
		t.Fatalf("finding provenance lost: %+v", finding)
	}

}

func TestFindingStatsMergeLiveAndArchived(t *testing.T) {
	live := mockdb.NewMockStatisticsStore(t)
	archives := mockdb.NewMockTaskArchiveStore(t)
	s := &service{findings: mockdb.NewMockFindingStore(t), statistics: live, archives: archives}
	live.EXPECT().FindingStats().Return(&db.FindingStats{
		Total: 1, Low: 1, VulnClasses: []string{"a"}, Tasks: []db.FindingTaskOption{{ID: 42}},
	}, nil).Once()
	archives.EXPECT().ArchivedTaskAggregates().Return([]db.TaskArchiveAggregate{{
		FindingStats: db.FindingStats{Total: 2, Pending: 1, Critical: 1, High: 1, VulnClasses: []string{"z", "a", ""}},
	}}, nil).Once()
	out, err := s.FindingStats(t.Context())
	require.NoError(t, err)
	require.Equal(t, &dto.FindingStats{
		Total: 3, Pending: 1, Critical: 1, High: 1, Low: 1,
		VulnClasses: []string{"a", "z"}, Tasks: []dto.FindingTaskOption{{ID: 42}},
	}, out)
}

func TestFindingStatsErrors(t *testing.T) {
	for _, source := range []string{"live", "archive"} {
		t.Run(source, func(t *testing.T) {
			live := mockdb.NewMockStatisticsStore(t)
			archives := mockdb.NewMockTaskArchiveStore(t)
			s := &service{findings: mockdb.NewMockFindingStore(t), statistics: live, archives: archives}
			failure := errors.New("read failed")
			if source == "live" {
				live.EXPECT().FindingStats().Return(nil, failure).Once()
			} else {
				live.EXPECT().FindingStats().Return(&db.FindingStats{}, nil).Once()
				archives.EXPECT().ArchivedTaskAggregates().Return(nil, failure).Once()
			}
			_, err := s.FindingStats(t.Context())
			require.ErrorIs(t, err, failure)
		})
	}
}

func TestFindingStatsPreserveNullAndEmptyTasks(t *testing.T) {
	for _, empty := range []bool{false, true} {
		live := mockdb.NewMockStatisticsStore(t)
		archives := mockdb.NewMockTaskArchiveStore(t)
		s := &service{findings: mockdb.NewMockFindingStore(t), statistics: live, archives: archives}
		record := &db.FindingStats{}
		want := &dto.FindingStats{}
		if empty {
			record.Tasks = []db.FindingTaskOption{}
			want.Tasks = []dto.FindingTaskOption{}
		}
		live.EXPECT().FindingStats().Return(record, nil).Once()
		archives.EXPECT().ArchivedTaskAggregates().Return(nil, nil).Once()
		out, err := s.FindingStats(t.Context())
		require.NoError(t, err)
		require.Equal(t, want, out)
	}
}

func TestFindingExportsHandOffCompletedFiles(t *testing.T) {
	for format, name := range map[string]string{"json": "findings.json", "csv": "findings.csv", "md-single": "findings.md", "md-zip": "findings.zip"} {
		t.Run(format, func(t *testing.T) {
			store := mockdb.NewMockFindingStore(t)
			stage := t.TempDir()
			downloads := mockruntime.NewMockExplorationDownloads(t)
			downloads.EXPECT().BeginExport().Return(42, stage, nil).Once()
			var data []byte
			downloads.EXPECT().OpenExport(t.Context(), uint64(42), name).RunAndReturn(func(_ context.Context, _ uint64, file string) (int64, error) {
				var err error
				data, err = os.ReadFile(filepath.Join(stage, file))
				return int64(len(data)), err
			}).Once()
			rows := []*db.DBFinding{{ID: 9007199254740993, Name: "example", VulnClass: "fixture", Severity: "low", TrafficBindings: []db.FindingTrafficBinding{}}}
			store.EXPECT().ListFindingsForExport(db.FindingFilter{}, []int64{9007199254740993}).Return(rows, nil).Once()
			metadata := mockdb.NewMockEvidenceStore(t)
			metadata.EXPECT().WithExport(t.Context(), []int64{rows[0].ID}, mock.Anything).RunAndReturn(func(_ context.Context, _ []int64, export func([]db.FindingEvidenceExport) error) error {
				return export([]db.FindingEvidenceExport{{FindingID: rows[0].ID, Traffic: &db.FindingTraffic{Bindings: []db.FindingTrafficBinding{}}}})
			}).Once()
			bodies := mockfinding.NewMockStore(t)
			if format == "md-zip" {
				bodies.EXPECT().CopySnapshots([]db.TrafficEvidenceSnapshot(nil), stage).Return(nil).Once()
			}
			s := &service{findings: store, downloads: downloads, evidenceMetadata: metadata, evidenceBodies: bodies}
			out, err := s.ExportFindings(t.Context(), dto.FindingExportQuery{Scope: "selected", Format: format, IDs: []int64{9007199254740993}})
			require.NoError(t, err)
			require.Equal(t, uint64(42), out.ID)
			require.Equal(t, int64(len(data)), out.Size)
			require.NotEmpty(t, data)
			if format == "json" {
				var got []dto.Finding
				require.NoError(t, json.Unmarshal(data, &got))
				require.Equal(t, "9007199254740993", got[0].ID)
				require.Equal(t, "pending", got[0].Status)
			}
			if format == "md-zip" {
				archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
				require.NoError(t, err)
				require.Len(t, archive.File, 1)
				require.True(t, out.Range)
			} else {
				require.False(t, out.Range)
			}
		})
	}
}

func TestFindingExportFailureReleasesReservation(t *testing.T) {
	for _, step := range []string{"staging", "open"} {
		t.Run(step, func(t *testing.T) {
			store := mockdb.NewMockFindingStore(t)
			store.EXPECT().ListFindingsForExport(db.FindingFilter{}, []int64(nil)).Return([]*db.DBFinding{}, nil).Once()
			downloads := mockruntime.NewMockExplorationDownloads(t)
			downloads.EXPECT().BeginExport().Return(42, t.TempDir(), nil).Once()
			downloads.EXPECT().Close(uint64(42)).Once()
			var stageErr error
			failure := db.ErrEvidenceConflict
			if step == "staging" {
				stageErr = failure
			} else {
				failure = errors.New("open export failed")
				downloads.EXPECT().OpenExport(t.Context(), uint64(42), "findings.json").Return(0, failure).Once()
			}
			metadata := mockdb.NewMockEvidenceStore(t)
			metadata.EXPECT().WithExport(t.Context(), []int64{}, mock.Anything).Return(stageErr).Once()
			s := &service{findings: store, downloads: downloads, evidenceMetadata: metadata}
			_, err := s.ExportFindings(t.Context(), dto.FindingExportQuery{Scope: "all", Format: "json"})
			require.ErrorContains(t, err, failure.Error())
		})
	}
}

type fakeActivityStream struct {
	published []db.Activity
	tasks     []string
}

func (s *fakeActivityStream) Subscribe(string) (<-chan db.Activity, func()) {
	panic("unexpected subscribe")
}

func (s *fakeActivityStream) Publish(task string, a db.Activity) {
	s.tasks = append(s.tasks, task)
	s.published = append(s.published, a)
}

var _ explorationruntime.Stream = (*fakeActivityStream)(nil)

type fakeChatRuntime struct {
	ready  bool
	reason string
}

func (c fakeChatRuntime) ChatAvailable(string) bool     { return c.ready }
func (c fakeChatRuntime) ChatUnavailableReason() string { return c.reason }

var _ explorationruntime.ChatAvailability = fakeChatRuntime{}

func findingWithOrigin(id int64) *db.DBFinding {
	taskID, nodeID := int64(7), int64(11)
	return &db.DBFinding{ID: id, TaskID: &taskID, NodeID: &nodeID}
}

func deepenService(t *testing.T, findings db.FindingStore, exp db.ExplorationStore, nodes db.ExplorationNodeStore,
	registry *mockruntime.MockTaskRegistry, engine *mockruntime.MockEngine, scheduler *mockruntime.MockTaskScheduler, stream *fakeActivityStream) *service {
	t.Helper()
	return &service{
		findings:   findings,
		registry:   registry,
		engine:     engine,
		scheduler:  scheduler,
		activities: stream,
		nodes:      nodes,
		store:      exp,
	}
}

func TestDeepenFindingValidatesBeforeReading(t *testing.T) {
	store := mockdb.NewMockFindingStore(t)
	s := &service{findings: store}
	for _, in := range []dto.FindingDeepen{
		{FindingID: 0, Description: "x"},
		{FindingID: 1, Description: "   "},
		{FindingID: 1, Description: strings.Repeat("x", maxFindingFollowUpRunes+1)},
	} {
		_, err := s.DeepenFinding(t.Context(), in)
		var app *apperrors.Error
		require.ErrorAs(t, err, &app)
		require.Equal(t, apperrors.Invalid, app.Kind)
	}
}

func TestDeepenFindingReturnsConflictForUnavailableOrigin(t *testing.T) {
	store := mockdb.NewMockFindingStore(t)
	s := &service{findings: store}
	store.EXPECT().GetFinding(int64(1)).Return(nil, nil).Once()
	_, err := s.DeepenFinding(t.Context(), dto.FindingDeepen{FindingID: 1, Description: "dig"})
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.NotFound, app.Kind)

	orphan := &db.DBFinding{ID: 1}
	store.EXPECT().GetFinding(int64(1)).Return(orphan, nil).Once()
	_, err = s.DeepenFinding(t.Context(), dto.FindingDeepen{FindingID: 1, Description: "dig"})
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Conflict, app.Kind)
}

func TestDeepenFindingPublishesCommittedIntentOnly(t *testing.T) {
	store := mockdb.NewMockFindingStore(t)
	exp := mockdb.NewMockExplorationStore(t)
	nodes := mockdb.NewMockExplorationNodeStore(t)
	registry := mockruntime.NewMockTaskRegistry(t)
	engine := mockruntime.NewMockEngine(t)
	scheduler := mockruntime.NewMockTaskScheduler(t)
	stream := &fakeActivityStream{}
	committed := db.Activity{ID: 55, Worker: "system", Kind: "text", Summary: findingFollowUpAuditSummary,
		Detail: "chain it", CreatedAt: time.Now()}
	nodeID := int64(21)
	committed.NodeID = &nodeID

	store.EXPECT().GetFinding(int64(3)).Return(findingWithOrigin(3), nil).Once()
	registry.EXPECT().ExplorationID("7").Return(int64(11), true).Once()
	ended := false
	engine.EXPECT().BeginOperation("7").Return(func() { ended = true }, true).Once()
	exp.EXPECT().AddFindingFollowUpIntent(int64(11), int64(3), int64(11), "chain it",
		db.Activity{Worker: "system", Kind: "text", Summary: findingFollowUpAuditSummary, Detail: "chain it"}).
		Return(int64(21), committed, nil).Once()
	scheduler.EXPECT().Admit("7", "resume").Return(false, nil).Once()
	engine.EXPECT().Touch("7").Once()
	nodes.EXPECT().GetNode(int64(11), int64(21)).Return(&db.Node{ID: 21, State: "open"}, nil).Once()

	s := deepenService(t, store, exp, nodes, registry, engine, scheduler, stream)
	out, err := s.DeepenFinding(t.Context(), dto.FindingDeepen{FindingID: 3, Description: "  chain it  "})
	require.NoError(t, err)
	require.Equal(t, dto.FindingDeepenResult{TaskID: "7", IntentID: "21", State: "open"}, out)
	require.True(t, ended)
	require.Equal(t, []string{"7"}, stream.tasks)
	require.Equal(t, []db.Activity{committed}, stream.published)
}

func TestDeepenFindingDiscardsIntentWhenAdmissionFails(t *testing.T) {
	store := mockdb.NewMockFindingStore(t)
	exp := mockdb.NewMockExplorationStore(t)
	nodes := mockdb.NewMockExplorationNodeStore(t)
	registry := mockruntime.NewMockTaskRegistry(t)
	engine := mockruntime.NewMockEngine(t)
	scheduler := mockruntime.NewMockTaskScheduler(t)
	stream := &fakeActivityStream{}

	store.EXPECT().GetFinding(int64(3)).Return(findingWithOrigin(3), nil).Once()
	registry.EXPECT().ExplorationID("7").Return(int64(11), true).Once()
	engine.EXPECT().BeginOperation("7").Return(func() {}, true).Once()
	exp.EXPECT().AddFindingFollowUpIntent(int64(11), int64(3), int64(11), "dig", db.Activity{
		Worker: "system", Kind: "text", Summary: findingFollowUpAuditSummary, Detail: "dig"}).
		Return(int64(21), db.Activity{}, nil).Once()
	scheduler.EXPECT().Admit("7", "resume").Return(false, errors.New("admission rejected")).Once()
	nodes.EXPECT().DiscardOpenIntent(int64(11), int64(21)).Return(nil).Once()

	_, err := deepenService(t, store, exp, nodes, registry, engine, scheduler, stream).DeepenFinding(t.Context(),
		dto.FindingDeepen{FindingID: 3, Description: "dig"})
	require.ErrorContains(t, err, "admission rejected")
	require.Empty(t, stream.published)
}

func TestDeepenFindingMapsUnavailableNodeAndBusyTask(t *testing.T) {
	store := mockdb.NewMockFindingStore(t)
	exp := mockdb.NewMockExplorationStore(t)
	nodes := mockdb.NewMockExplorationNodeStore(t)
	registry := mockruntime.NewMockTaskRegistry(t)
	engine := mockruntime.NewMockEngine(t)
	store.EXPECT().GetFinding(int64(3)).Return(findingWithOrigin(3), nil).Twice()
	registry.EXPECT().ExplorationID("7").Return(int64(11), true).Twice()
	engine.EXPECT().BeginOperation("7").Return(func() {}, true).Once()
	exp.EXPECT().AddFindingFollowUpIntent(int64(11), int64(3), int64(11), "dig", db.Activity{
		Worker: "system", Kind: "text", Summary: findingFollowUpAuditSummary, Detail: "dig"}).
		Return(0, db.Activity{}, db.ErrFindingOriginUnavailable).Once()
	// The second attempt stops at the busy execution gate.
	engine.EXPECT().BeginOperation("7").Return(nil, false).Once()

	s := deepenService(t, store, exp, nodes, registry, engine, mockruntime.NewMockTaskScheduler(t), &fakeActivityStream{})
	_, err := s.DeepenFinding(t.Context(), dto.FindingDeepen{FindingID: 3, Description: "dig"})
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Conflict, app.Kind)

	_, err = s.DeepenFinding(t.Context(), dto.FindingDeepen{FindingID: 3, Description: "dig"})
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Conflict, app.Kind)
}

func TestStartFindingRetestValidatesConfigurationInOrder(t *testing.T) {
	store := mockdb.NewMockFindingRetestStore(t)
	_, err := (&service{}).StartFindingRetest(t.Context(), dto.FindingRetestStart{FindingID: 1})
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Unavailable, app.Kind)

	findings, agents, tools := mockdb.NewMockFindingStore(t), mockdb.NewMockAgentStore(t), mockdb.NewMockToolStore(t)
	s := &service{retests: store, findings: findings, agents: agents, tools: tools}
	findings.EXPECT().GetFinding(int64(1)).Return(nil, nil).Once()
	_, err = s.StartFindingRetest(t.Context(), dto.FindingRetestStart{FindingID: 1})
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.NotFound, app.Kind)

	findings.EXPECT().GetFinding(int64(1)).Return(&db.DBFinding{ID: 1}, nil).Once()
	agents.EXPECT().GetAgentByKey(db.FindingRetestAgentKey).Return(&db.Agent{Key: db.FindingRetestAgentKey}, nil).Once()
	_, err = s.StartFindingRetest(t.Context(), dto.FindingRetestStart{FindingID: 1})
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Conflict, app.Kind)

	findings.EXPECT().GetFinding(int64(1)).Return(&db.DBFinding{ID: 1}, nil).Once()
	agents.EXPECT().GetAgentByKey(db.FindingRetestAgentKey).Return(&db.Agent{Key: db.FindingRetestAgentKey, Enabled: true}, nil).Once()
	tools.EXPECT().GetTool(t.Context(), "get_finding_retest_context").Return(&db.Tool{Key: "get_finding_retest_context", Enabled: true, Agents: []string{db.FindingRetestAgentKey}}, nil).Once()
	tools.EXPECT().GetTool(t.Context(), "record_finding_retest_result").Return(&db.Tool{Key: "record_finding_retest_result", Enabled: true}, nil).Once()
	_, err = s.StartFindingRetest(t.Context(), dto.FindingRetestStart{FindingID: 1})
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Conflict, app.Kind)
	require.Contains(t, app.Message, "record_finding_retest_result")
}

func TestStartFindingRetestChecksRuntimeBeforeCreating(t *testing.T) {
	store := mockdb.NewMockFindingRetestStore(t)
	s := startableService(t, store, fakeChatRuntime{reason: "LLM 未就绪"}, nil)
	_, err := s.StartFindingRetest(t.Context(), dto.FindingRetestStart{FindingID: 1})
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Unavailable, app.Kind)
	require.Equal(t, "LLM 未就绪", app.Message)
}

func startableService(t *testing.T, store *mockdb.MockFindingRetestStore, chat explorationruntime.ChatAvailability,
	conversations convruntime.Runtime) *service {
	t.Helper()
	findings, agents, tools := mockdb.NewMockFindingStore(t), mockdb.NewMockAgentStore(t), mockdb.NewMockToolStore(t)
	findings.EXPECT().GetFinding(int64(1)).Return(&db.DBFinding{ID: 1}, nil).Once()
	agents.EXPECT().GetAgentByKey(db.FindingRetestAgentKey).Return(&db.Agent{Key: db.FindingRetestAgentKey, Enabled: true}, nil).Once()
	for _, key := range findingRetestToolKeys {
		tools.EXPECT().GetTool(t.Context(), key).Return(&db.Tool{Key: key, Enabled: true, Agents: []string{db.FindingRetestAgentKey}}, nil).Once()
	}
	return &service{retests: store, findings: findings, agents: agents, tools: tools,
		chat: chat, conversations: conversations}
}

func TestStartFindingRetestCreatesConversationOnce(t *testing.T) {
	store := mockdb.NewMockFindingRetestStore(t)
	conversations := mockruntime.NewMockConversationRuntime(t)
	s := startableService(t, store, fakeChatRuntime{ready: true}, conversations)
	conversationID := int64(9)
	retest := &db.FindingRetest{ID: 4, FindingID: 1, ConversationID: &conversationID, Status: "pending", Notes: "only the API"}
	store.EXPECT().CreateFindingRetest(t.Context(), int64(1), "only the API").Return(retest,
		&db.Conversation{ID: conversationID, AgentKey: db.FindingRetestAgentKey, Title: "复测 #1"}, true, nil).Once()
	conversations.EXPECT().StartTurn(
		dto.Conversation{ID: conversationID, AgentKey: db.FindingRetestAgentKey, Title: "复测 #1"},
		dto.ConversationTurn{Message: retest.InitialMessage()},
	).Once()
	out, err := s.StartFindingRetest(t.Context(), dto.FindingRetestStart{FindingID: 1, Notes: "  only the API  "})
	require.NoError(t, err)
	require.True(t, out.Created)
	require.Equal(t, int64(4), out.Retest.ID)
	conversations.AssertNumberOfCalls(t, "StartTurn", 1)

	s = startableService(t, store, fakeChatRuntime{ready: true}, conversations)
	store.EXPECT().CreateFindingRetest(t.Context(), int64(1), "").Return(retest, nil, false, nil).Once()
	again, err := s.StartFindingRetest(t.Context(), dto.FindingRetestStart{FindingID: 1})
	require.NoError(t, err)
	require.False(t, again.Created)
}

func TestEvidenceTrafficAccess(t *testing.T) {
	s := &service{}
	task := dto.ExplorationTask{ID: "5", SourceTaskIDs: []int64{7}}
	own, inherited, other := int64(5), int64(7), int64(8)
	require.NoError(t, s.CheckTrafficAccess(task, &own, true))
	require.NoError(t, s.CheckTrafficAccess(task, &inherited, false))
	var app *apperrors.Error
	require.ErrorAs(t, s.CheckTrafficAccess(task, &inherited, true), &app)
	require.Equal(t, apperrors.Forbidden, app.Kind)
	for _, owner := range []*int64{&other, nil} {
		require.ErrorAs(t, s.CheckTrafficAccess(task, owner, false), &app)
		require.Equal(t, apperrors.NotFound, app.Kind)
	}
}
