package exploration

import (
	"encoding/json"
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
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
	local, source := mockdb.NewMockExplorationStore(t), mockdb.NewMockExplorationStore(t)
	s := testService(t, local)
	s.findings = store
	local.EXPECT().ListByKind(db.KindFinding, 200).Return([]*db.Node{{ID: 10, Payload: json.RawMessage(`{"severity":"low","summary":"local"}`)}}, nil).Once()
	store.EXPECT().FindingMetaByNodeID(int64(1)).Return(map[int64]db.FindingMeta{10: {ID: 100, Status: "confirmed", TrafficCount: 2}}, nil).Once()
	local.EXPECT().DirectSources().Return([]db.TaskSource{{TaskID: 3, ExplorationID: 103, Description: "source"}}, nil).Once()
	local.EXPECT().ForExploration(int64(103)).Return(source).Once()
	source.EXPECT().ListByKind(db.KindFinding, 200).Return([]*db.Node{{ID: 11}}, nil).Once()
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

func TestFindingGroupsUseLiveStatusAndStatisticsIncludeArchives(t *testing.T) {
	store := mockdb.NewMockFindingStore(t)
	stats := mockdb.NewMockStatisticsStore(t)
	archives := mockdb.NewMockTaskArchiveStore(t)
	archives.EXPECT().ArchivedTaskAggregates().Return(nil, nil).Once()
	id, unloaded := int64(1), int64(2)
	queries := mockruntime.NewMockTaskReader(t)
	queries.EXPECT().TaskStatus("1").Return("running", true).Once()
	queries.EXPECT().TaskStatus("2").Return("", false).Once()
	s := &service{findings: store, statistics: stats, archives: archives, queries: queries}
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
