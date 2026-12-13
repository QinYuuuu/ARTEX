package exploration

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/explorationruntime"
	"github.com/stretchr/testify/require"
)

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

func (c fakeChatRuntime) Available(string) bool     { return c.ready }
func (c fakeChatRuntime) UnavailableReason() string { return c.reason }

var _ explorationruntime.ChatAvailability = fakeChatRuntime{}

type fakeConversationStarter struct{ started []string }

func (c *fakeConversationStarter) StartTurn(_ dto.Conversation, turn dto.ConversationTurn) {
	c.started = append(c.started, turn.Message)
}

func findingWithOrigin(id int64) *db.DBFinding {
	taskID, nodeID := int64(7), int64(11)
	return &db.DBFinding{ID: id, TaskID: &taskID, NodeID: &nodeID}
}

func deepenService(t *testing.T, findings db.FindingStore, exp db.ExplorationStore,
	registry *mockruntime.MockTaskRegistry, stream *fakeActivityStream) *service {
	t.Helper()
	return &service{
		findings:   findings,
		registry:   registry,
		activities: stream,
		store: func(id int64) db.ExplorationStore {
			require.EqualValues(t, 11, id)
			return exp
		},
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
	registry := mockruntime.NewMockTaskRegistry(t)
	stream := &fakeActivityStream{}
	committed := db.Activity{ID: 55, Worker: "system", Kind: "text", Summary: findingFollowUpAuditSummary,
		Detail: "chain it", CreatedAt: time.Now()}
	nodeID := int64(21)
	committed.NodeID = &nodeID

	store.EXPECT().GetFinding(int64(3)).Return(findingWithOrigin(3), nil).Once()
	registry.EXPECT().ExplorationID("7").Return(int64(11), true).Once()
	ended := false
	registry.EXPECT().BeginOperation("7").Return(func() { ended = true }, true).Once()
	exp.EXPECT().AddFindingFollowUpIntent(int64(3), int64(11), "chain it",
		db.Activity{Worker: "system", Kind: "text", Summary: findingFollowUpAuditSummary, Detail: "chain it"}).
		Return(int64(21), committed, nil).Once()
	registry.EXPECT().Admit("7", "resume").Return(false, nil).Once()
	registry.EXPECT().Touch("7").Once()
	exp.EXPECT().GetNode(int64(21)).Return(&db.Node{ID: 21, State: "open"}, nil).Once()

	s := deepenService(t, store, exp, registry, stream)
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
	registry := mockruntime.NewMockTaskRegistry(t)
	stream := &fakeActivityStream{}

	store.EXPECT().GetFinding(int64(3)).Return(findingWithOrigin(3), nil).Once()
	registry.EXPECT().ExplorationID("7").Return(int64(11), true).Once()
	registry.EXPECT().BeginOperation("7").Return(func() {}, true).Once()
	exp.EXPECT().AddFindingFollowUpIntent(int64(3), int64(11), "dig", db.Activity{
		Worker: "system", Kind: "text", Summary: findingFollowUpAuditSummary, Detail: "dig"}).
		Return(int64(21), db.Activity{}, nil).Once()
	registry.EXPECT().Admit("7", "resume").Return(false, errors.New("admission rejected")).Once()
	exp.EXPECT().DiscardOpenIntent(int64(21)).Return(nil).Once()

	_, err := deepenService(t, store, exp, registry, stream).DeepenFinding(t.Context(),
		dto.FindingDeepen{FindingID: 3, Description: "dig"})
	require.ErrorContains(t, err, "admission rejected")
	require.Empty(t, stream.published)
}

func TestDeepenFindingMapsUnavailableNodeAndBusyTask(t *testing.T) {
	store := mockdb.NewMockFindingStore(t)
	exp := mockdb.NewMockExplorationStore(t)
	registry := mockruntime.NewMockTaskRegistry(t)
	store.EXPECT().GetFinding(int64(3)).Return(findingWithOrigin(3), nil).Twice()
	registry.EXPECT().ExplorationID("7").Return(int64(11), true).Twice()
	registry.EXPECT().BeginOperation("7").Return(func() {}, true).Once()
	exp.EXPECT().AddFindingFollowUpIntent(int64(3), int64(11), "dig", db.Activity{
		Worker: "system", Kind: "text", Summary: findingFollowUpAuditSummary, Detail: "dig"}).
		Return(0, db.Activity{}, db.ErrFindingOriginUnavailable).Once()
	// The second attempt stops at the busy execution gate.
	registry.EXPECT().BeginOperation("7").Return(nil, false).Once()

	s := deepenService(t, store, exp, registry, &fakeActivityStream{})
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
	s := startableService(t, store, fakeChatRuntime{reason: "LLM 未就绪"}, t.Context(), nil)
	_, err := s.StartFindingRetest(t.Context(), dto.FindingRetestStart{FindingID: 1})
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Unavailable, app.Kind)
	require.Equal(t, "LLM 未就绪", app.Message)
}

func startableService(t *testing.T, store *mockdb.MockFindingRetestStore, chat explorationruntime.ChatAvailability,
	ctx context.Context, conversations conversationStarter) *service {
	t.Helper()
	findings, agents, tools := mockdb.NewMockFindingStore(t), mockdb.NewMockAgentStore(t), mockdb.NewMockToolStore(t)
	findings.EXPECT().GetFinding(int64(1)).Return(&db.DBFinding{ID: 1}, nil).Once()
	agents.EXPECT().GetAgentByKey(db.FindingRetestAgentKey).Return(&db.Agent{Key: db.FindingRetestAgentKey, Enabled: true}, nil).Once()
	for _, key := range findingRetestToolKeys {
		tools.EXPECT().GetTool(t.Context(), key).Return(&db.Tool{Key: key, Enabled: true, Agents: []string{db.FindingRetestAgentKey}}, nil).Once()
	}
	return &service{retests: store, findings: findings, agents: agents, tools: tools,
		chat: chat, ctx: ctx, conversations: conversations}
}

func TestStartFindingRetestCreatesConversationOnce(t *testing.T) {
	store := mockdb.NewMockFindingRetestStore(t)
	conversations := &fakeConversationStarter{}
	s := startableService(t, store, fakeChatRuntime{ready: true}, t.Context(), conversations)
	conversationID := int64(9)
	retest := &db.FindingRetest{ID: 4, FindingID: 1, ConversationID: &conversationID, Status: "pending", Notes: "only the API"}
	store.EXPECT().CreateFindingRetest(t.Context(), int64(1), "only the API").Return(retest,
		&db.Conversation{ID: conversationID, AgentKey: db.FindingRetestAgentKey, Title: "复测 #1"}, true, nil).Once()
	out, err := s.StartFindingRetest(t.Context(), dto.FindingRetestStart{FindingID: 1, Notes: "  only the API  "})
	require.NoError(t, err)
	require.True(t, out.Created)
	require.Equal(t, int64(4), out.Retest.ID)
	require.Len(t, conversations.started, 1)
	require.Equal(t, retest.InitialMessage(), conversations.started[0])

	s = startableService(t, store, fakeChatRuntime{ready: true}, t.Context(), conversations)
	store.EXPECT().CreateFindingRetest(t.Context(), int64(1), "").Return(retest, nil, false, nil).Once()
	again, err := s.StartFindingRetest(t.Context(), dto.FindingRetestStart{FindingID: 1})
	require.NoError(t, err)
	require.False(t, again.Created)
	require.Len(t, conversations.started, 1, "an already-running retest must not dispatch a second run")
}

func TestStartFindingRetestReportsChatAndShutdown(t *testing.T) {
	store := mockdb.NewMockFindingRetestStore(t)
	s := startableService(t, store, fakeChatRuntime{reason: "LLM 未就绪"}, t.Context(), nil)
	_, err := s.StartFindingRetest(t.Context(), dto.FindingRetestStart{FindingID: 1})
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Unavailable, app.Kind)
	require.Equal(t, "LLM 未就绪", app.Message)

	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	s = startableService(t, store, fakeChatRuntime{ready: true}, stopped, nil)
	_, err = s.StartFindingRetest(t.Context(), dto.FindingRetestStart{FindingID: 1})
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Unavailable, app.Kind)
	require.Equal(t, "服务正在停止", app.Message)
}
