package exploration

import (
	"errors"
	"strings"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/exploration"
	"github.com/stretchr/testify/require"
)

type fakeTaskWork struct {
	beginOK   bool
	ended     bool
	addErr    error
	intentID  int64
	admitErr  error
	queued    bool
	state     string
	begun     bool
	discards  []int64
	publishes int
	touches   int

	addedFindingID int64
	addedNodeID    int64
	addedDesc      string
	addedAudit     dto.Activity
}

func (w *fakeTaskWork) BeginOperation() (func(), bool) {
	if !w.beginOK {
		return nil, false
	}
	w.begun = true
	return func() { w.ended = true }, true
}

func (w *fakeTaskWork) AddFindingFollowUpIntent(findingID, nodeID int64, description string, audit dto.Activity) (int64, error) {
	w.addedFindingID, w.addedNodeID, w.addedDesc, w.addedAudit = findingID, nodeID, description, audit
	return w.intentID, w.addErr
}

func (w *fakeTaskWork) DiscardOpenIntent(intentID int64) error {
	w.discards = append(w.discards, intentID)
	return nil
}

func (w *fakeTaskWork) AdmitFollowUp() (bool, error) { return w.queued, w.admitErr }
func (w *fakeTaskWork) PublishFollowUp()             { w.publishes++ }
func (w *fakeTaskWork) Touch()                       { w.touches++ }
func (w *fakeTaskWork) IntentState(int64) (string, bool) {
	if w.state == "" {
		return "", false
	}
	return w.state, true
}

func deepRuntime(work *fakeTaskWork) legacy.Bindings {
	return legacy.Bindings{
		ResolveTaskFunc: func(string) (dto.ExplorationTask, bool) { return dto.ExplorationTask{}, false },
		SubscribeFunc:   func(string) (<-chan db.Activity, func()) { return nil, func() {} },
		TaskWorkFunc: func(id string) (legacy.TaskWork, bool) {
			if id != "7" || work == nil {
				return nil, false
			}
			return work, true
		},
	}
}

func findingWithOrigin(id int64) *db.DBFinding {
	taskID, nodeID := int64(7), int64(11)
	return &db.DBFinding{ID: id, TaskID: &taskID, NodeID: &nodeID}
}

func TestDeepenFindingValidatesBeforeReading(t *testing.T) {
	store := mockdb.NewMockFindingStore(t)
	s := &service{findings: store, runtime: deepRuntime(&fakeTaskWork{})}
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
	s := &service{findings: store, runtime: deepRuntime(nil)}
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
	work := &fakeTaskWork{beginOK: true, intentID: 21, state: "open"}
	s := &service{findings: store, runtime: deepRuntime(work)}
	store.EXPECT().GetFinding(int64(3)).Return(findingWithOrigin(3), nil).Once()
	out, err := s.DeepenFinding(t.Context(), dto.FindingDeepen{FindingID: 3, Description: "  chain it  "})
	require.NoError(t, err)
	require.Equal(t, dto.FindingDeepenResult{TaskID: "7", IntentID: "21", State: "open"}, out)
	require.True(t, work.begun)
	require.True(t, work.ended)
	require.Equal(t, int64(3), work.addedFindingID)
	require.Equal(t, int64(11), work.addedNodeID)
	require.Equal(t, "chain it", work.addedDesc)
	require.Equal(t, dto.Activity{Worker: "system", Kind: "text", Summary: findingFollowUpAuditSummary, Detail: "chain it"}, work.addedAudit)
	require.Equal(t, 1, work.publishes)
	require.Equal(t, 1, work.touches)
	require.Empty(t, work.discards)
}

func TestDeepenFindingDiscardsIntentWhenAdmissionFails(t *testing.T) {
	store := mockdb.NewMockFindingStore(t)
	work := &fakeTaskWork{beginOK: true, intentID: 21, admitErr: errors.New("admission rejected")}
	s := &service{findings: store, runtime: deepRuntime(work)}
	store.EXPECT().GetFinding(int64(3)).Return(findingWithOrigin(3), nil).Once()
	_, err := s.DeepenFinding(t.Context(), dto.FindingDeepen{FindingID: 3, Description: "dig"})
	require.ErrorContains(t, err, "admission rejected")
	require.Equal(t, []int64{21}, work.discards)
	require.Zero(t, work.publishes)
	require.Zero(t, work.touches)
}

func TestDeepenFindingMapsUnavailableNodeAndBusyTask(t *testing.T) {
	store := mockdb.NewMockFindingStore(t)
	work := &fakeTaskWork{beginOK: true, addErr: db.ErrFindingOriginUnavailable}
	s := &service{findings: store, runtime: deepRuntime(work)}
	store.EXPECT().GetFinding(int64(3)).Return(findingWithOrigin(3), nil).Twice()
	_, err := s.DeepenFinding(t.Context(), dto.FindingDeepen{FindingID: 3, Description: "dig"})
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Conflict, app.Kind)

	busy := &fakeTaskWork{beginOK: false}
	s = &service{findings: store, runtime: deepRuntime(busy)}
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

	s := &service{retests: store}
	store.EXPECT().GetFinding(int64(1)).Return(nil, nil).Once()
	_, err = s.StartFindingRetest(t.Context(), dto.FindingRetestStart{FindingID: 1})
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.NotFound, app.Kind)

	store.EXPECT().GetFinding(int64(1)).Return(&db.DBFinding{ID: 1}, nil).Once()
	store.EXPECT().GetAgentByKey(db.FindingRetestAgentKey).Return(&db.Agent{Key: db.FindingRetestAgentKey}, nil).Once()
	_, err = s.StartFindingRetest(t.Context(), dto.FindingRetestStart{FindingID: 1})
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Conflict, app.Kind)

	store.EXPECT().GetFinding(int64(1)).Return(&db.DBFinding{ID: 1}, nil).Once()
	store.EXPECT().GetAgentByKey(db.FindingRetestAgentKey).Return(&db.Agent{Key: db.FindingRetestAgentKey, Enabled: true}, nil).Once()
	store.EXPECT().GetTool("get_finding_retest_context").Return(&db.Tool{Key: "get_finding_retest_context", Enabled: true, Agents: []string{db.FindingRetestAgentKey}}, nil).Once()
	store.EXPECT().GetTool("record_finding_retest_result").Return(&db.Tool{Key: "record_finding_retest_result", Enabled: true}, nil).Once()
	_, err = s.StartFindingRetest(t.Context(), dto.FindingRetestStart{FindingID: 1})
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Conflict, app.Kind)
	require.Contains(t, app.Message, "record_finding_retest_result")
}

func TestStartFindingRetestChecksRuntimeBeforeCreating(t *testing.T) {
	store := mockdb.NewMockFindingRetestStore(t)
	s := startableService(t, store, retestRuntime(false, false))
	_, err := s.StartFindingRetest(t.Context(), dto.FindingRetestStart{FindingID: 1})
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Unavailable, app.Kind)
	require.Equal(t, "LLM 未就绪", app.Message)
}

type fakeConversationRuntime struct {
	legacy.Bindings
	ready    bool
	reason   string
	stopping bool
	started  []string
}

func (r *fakeConversationRuntime) ChatAvailability() (bool, string) { return r.ready, r.reason }
func (r *fakeConversationRuntime) Stopping() bool                   { return r.stopping }
func (r *fakeConversationRuntime) StartConversation(c dto.Conversation, message string) {
	r.started = append(r.started, message)
}

func retestRuntime(ready, stopping bool) *fakeConversationRuntime {
	return &fakeConversationRuntime{ready: ready, reason: "LLM 未就绪", stopping: stopping}
}

func startableService(t *testing.T, store *mockdb.MockFindingRetestStore, runtime *fakeConversationRuntime) *service {
	t.Helper()
	store.EXPECT().GetFinding(int64(1)).Return(&db.DBFinding{ID: 1}, nil).Once()
	store.EXPECT().GetAgentByKey(db.FindingRetestAgentKey).Return(&db.Agent{Key: db.FindingRetestAgentKey, Enabled: true}, nil).Once()
	for _, key := range findingRetestToolKeys {
		store.EXPECT().GetTool(key).Return(&db.Tool{Key: key, Enabled: true, Agents: []string{db.FindingRetestAgentKey}}, nil).Once()
	}
	return &service{retests: store, runtime: runtime}
}

func TestStartFindingRetestCreatesConversationOnce(t *testing.T) {
	store := mockdb.NewMockFindingRetestStore(t)
	runtime := retestRuntime(true, false)
	s := startableService(t, store, runtime)
	conversationID := int64(9)
	retest := &db.FindingRetest{ID: 4, FindingID: 1, ConversationID: &conversationID, Status: "pending", Notes: "only the API"}
	store.EXPECT().CreateFindingRetest(t.Context(), int64(1), "only the API").Return(retest,
		&db.Conversation{ID: conversationID, AgentKey: db.FindingRetestAgentKey, Title: "复测 #1"}, true, nil).Once()
	out, err := s.StartFindingRetest(t.Context(), dto.FindingRetestStart{FindingID: 1, Notes: "  only the API  "})
	require.NoError(t, err)
	require.True(t, out.Created)
	require.Equal(t, int64(4), out.Retest.ID)
	require.Len(t, runtime.started, 1)
	require.Equal(t, retest.InitialMessage(), runtime.started[0])

	store.EXPECT().GetFinding(int64(1)).Return(&db.DBFinding{ID: 1}, nil).Once()
	store.EXPECT().GetAgentByKey(db.FindingRetestAgentKey).Return(&db.Agent{Key: db.FindingRetestAgentKey, Enabled: true}, nil).Once()
	for _, key := range findingRetestToolKeys {
		store.EXPECT().GetTool(key).Return(&db.Tool{Key: key, Enabled: true, Agents: []string{db.FindingRetestAgentKey}}, nil).Once()
	}
	store.EXPECT().CreateFindingRetest(t.Context(), int64(1), "").Return(retest, nil, false, nil).Once()
	again, err := s.StartFindingRetest(t.Context(), dto.FindingRetestStart{FindingID: 1})
	require.NoError(t, err)
	require.False(t, again.Created)
	require.Len(t, runtime.started, 1, "an already-running retest must not dispatch a second run")
}

func TestStartFindingRetestReportsChatAndShutdown(t *testing.T) {
	store := mockdb.NewMockFindingRetestStore(t)
	s := startableService(t, store, retestRuntime(false, false))
	_, err := s.StartFindingRetest(t.Context(), dto.FindingRetestStart{FindingID: 1})
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Unavailable, app.Kind)
	require.Equal(t, "LLM 未就绪", app.Message)

	s = startableService(t, store, retestRuntime(true, true))
	_, err = s.StartFindingRetest(t.Context(), dto.FindingRetestStart{FindingID: 1})
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Unavailable, app.Kind)
	require.Equal(t, "服务正在停止", app.Message)
}
