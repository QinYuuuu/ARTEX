package intercept

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	interceptruntime "github.com/Autumn-27/artex/internal/runtime/intercept"
	"github.com/stretchr/testify/require"
)

func validRule() dto.InterceptRuleInput {
	return dto.InterceptRuleInput{Name: "review", MatchTarget: "tool_name", MatchType: "regex", Pattern: "Read", Action: "ask", TimeoutAction: "deny"}
}
func TestRuleValidationAndPublication(t *testing.T) {
	store := mocks.NewMockInterceptStore(t)
	state := &interceptruntime.State{}
	loads := 0
	load := func() ([]interceptruntime.CompiledRule, map[string]bool, error) {
		loads++
		return []interceptruntime.CompiledRule{}, map[string]bool{}, nil
	}
	_, err := state.Rules(load)
	require.NoError(t, err)
	s := &service{store: store, engine: &engine{store: store, state: state}}
	in := validRule()
	for _, mutate := range []func(*dto.InterceptRuleInput){func(v *dto.InterceptRuleInput) { v.Name = "" }, func(v *dto.InterceptRuleInput) { v.MatchTarget = "bad" }, func(v *dto.InterceptRuleInput) { v.MatchType = "bad" }, func(v *dto.InterceptRuleInput) { v.Pattern = "" }, func(v *dto.InterceptRuleInput) { v.Pattern = "[" }, func(v *dto.InterceptRuleInput) { v.Action = "bad" }} {
		bad := in
		mutate(&bad)
		_, err := s.CreateRule(t.Context(), bad)
		requireKind(t, err, apperrors.Invalid)
		_, err = s.UpdateRule(t.Context(), 1, bad)
		requireKind(t, err, apperrors.Invalid)
	}
	failed := errors.New("write failed")
	store.EXPECT().CreateInterceptRule(in.Name, in.MatchTarget, in.MatchType, in.Pattern, in.Action, in.Message, in.Priority, in.Enabled, in.TimeoutEnabled, in.TimeoutSeconds, in.TimeoutAction).Return(db.InterceptRule{ID: 7}, nil).Once()
	out, err := s.CreateRule(t.Context(), in)
	require.NoError(t, err)
	require.Equal(t, int64(7), out.ID)
	_, err = state.Rules(load)
	require.NoError(t, err)
	require.Equal(t, 2, loads)
	store.EXPECT().UpdateInterceptRule(int64(7), in.Name, in.MatchTarget, in.MatchType, in.Pattern, in.Action, in.Message, in.Priority, in.Enabled, in.TimeoutEnabled, in.TimeoutSeconds, in.TimeoutAction).Return(db.InterceptRule{}, failed).Once()
	_, err = s.UpdateRule(t.Context(), 7, in)
	require.ErrorIs(t, err, failed)
	_, err = state.Rules(load)
	require.NoError(t, err)
	require.Equal(t, 2, loads)
	store.EXPECT().DeleteInterceptRule(int64(7)).Return(failed).Once()
	require.ErrorIs(t, s.DeleteRule(t.Context(), 7), failed)
	_, err = state.Rules(load)
	require.NoError(t, err)
	require.Equal(t, 2, loads)
	store.EXPECT().ToggleInterceptRule(int64(7), true).Return(nil).Once()
	require.NoError(t, s.ToggleRule(t.Context(), 7, true))
	_, err = state.Rules(load)
	require.NoError(t, err)
	require.Equal(t, 3, loads)
}
func requireKind(t *testing.T, err error, kind apperrors.Kind) {
	t.Helper()
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, kind, app.Kind)
}
func TestHistoryCompatibility(t *testing.T) {
	store := mocks.NewMockInterceptStore(t)
	s := &service{store: store}
	store.EXPECT().ListAllIntercepts(200).Return(nil, nil).Once()
	out, err := s.History(t.Context(), dto.InterceptQuery{})
	require.NoError(t, err)
	raw, _ := json.Marshal(out)
	require.JSONEq(t, `{"items":[],"total":0}`, string(raw))
	store.EXPECT().ListTaskIntercepts("task").Return([]db.InterceptApprovalRow{{InterceptPending: db.InterceptPending{ID: 3}}}, nil).Once()
	out, err = s.History(t.Context(), dto.InterceptQuery{TaskID: "task"})
	require.NoError(t, err)
	require.Equal(t, 1, out.Total)
	require.Equal(t, int64(3), out.Items[0].ID)
	require.Zero(t, out.Page)
	for _, tc := range []struct{ page, size, wantPage, wantSize int }{{0, 0, 1, 20}, {2, 999, 2, 100}} {
		filter := dto.InterceptApprovalFilter{Status: "denied", DecisionSource: "model"}
		store.EXPECT().ListTaskInterceptsPage("task", tc.wantPage, tc.wantSize, db.InterceptApprovalFilter(filter)).Return(nil, 2, nil).Once()
		out, err = s.History(t.Context(), dto.InterceptQuery{TaskID: "task", Page: tc.page, Size: tc.size, Filter: filter})
		require.NoError(t, err)
		require.Equal(t, tc.wantPage, out.Page)
		require.Equal(t, tc.wantSize, out.PageSize)
		require.NotNil(t, out.Items)
		require.Equal(t, 2, out.Total)
	}
	for _, filter := range []dto.InterceptApprovalFilter{{Status: "invalid"}, {DecisionSource: "MODEL"}} {
		_, err = s.History(t.Context(), dto.InterceptQuery{Filter: filter})
		requireKind(t, err, apperrors.Invalid)
	}
	store.EXPECT().ListInterceptRules().Return(nil, nil).Once()
	rules, err := s.ListRules(t.Context())
	require.NoError(t, err)
	require.Empty(t, rules)
	require.NotNil(t, rules)
	store.EXPECT().ListPendingIntercepts().Return(nil, nil).Once()
	pending, err := s.ListPending(t.Context())
	require.NoError(t, err)
	require.NotNil(t, pending)
}
func TestExecutionErrorsAndDTO(t *testing.T) {
	for _, tc := range []struct {
		err  error
		kind apperrors.Kind
	}{{db.ErrInterceptTaskDeleted, apperrors.Gone}, {db.ErrInterceptSessionDeleted, apperrors.Gone}, {db.ErrInterceptExecutionUnavailable, apperrors.Conflict}} {
		store := mocks.NewMockInterceptStore(t)
		s := &service{store: store}
		store.EXPECT().GetInterceptExecution(int64(1)).Return(nil, tc.err).Once()
		_, err := s.Execution(t.Context(), 1, 0)
		requireKind(t, err, tc.kind)
	}
	store := mocks.NewMockInterceptStore(t)
	s := &service{store: store}
	store.EXPECT().GetInterceptExecution(int64(1)).Return(nil, nil).Twice()
	_, err := s.Execution(t.Context(), 1, 0)
	requireKind(t, err, apperrors.NotFound)
	conversations := mocks.NewMockConversationStore(t)
	s.conversations = conversations
	conversations.EXPECT().GetConversation(int64(4)).Return(nil, nil).Once()
	_, err = s.Execution(t.Context(), 1, 4)
	requireKind(t, err, apperrors.Gone)
	ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("fixture", 8*3600))
	node := int64(9)
	store.EXPECT().GetInterceptExecution(int64(2)).Return(&db.InterceptExecution{Seq: 8, Items: []db.Activity{{ID: 8, NodeID: &node, CreatedAt: ts, Kind: "tool_use"}}}, nil).Once()
	out, err := s.Execution(t.Context(), 2, 0)
	require.NoError(t, err)
	require.Equal(t, "9", out.Items[0].IntentID)
	require.Equal(t, "2026-01-02T03:04:05+08:00", out.Items[0].TS)
	raw, _ := json.Marshal(out)
	require.Contains(t, string(raw), `"conversation_id":null`)
	require.Contains(t, string(raw), `"task_id":null`)
	audit := &db.InterceptAudit{Context: []db.InterceptContextEntry{}, ModelInput: json.RawMessage(`{"version":1}`), CapturedAt: ts, InitialAction: "ask"}
	row := &db.InterceptDetail{Audit: audit}
	store.EXPECT().GetInterceptDetail(int64(2)).Return(row, nil).Once()
	detail, err := s.Detail(t.Context(), 2)
	require.NoError(t, err)
	want, _ := json.Marshal(row)
	got, _ := json.Marshal(detail)
	require.JSONEq(t, string(want), string(got))
}
func TestDecisionConfigurationAndUnavailable(t *testing.T) {
	store := mocks.NewMockInterceptStore(t)
	settings := mocks.NewMockSettingsStore(t)
	state := &interceptruntime.State{}
	s := &service{store: store, engine: &engine{store: store, settings: settings, state: state}}
	requireKind(t, s.Decide(t.Context(), 1, "allow"), apperrors.Invalid)
	wait := state.AddPending(1)
	store.EXPECT().ResolveIntercept(int64(1), "allowed", "allow", "人工允许执行").Return(true, nil).Once()
	require.NoError(t, s.Decide(t.Context(), 1, "allowed"))
	require.True(t, <-wait)
	store.EXPECT().ResolveIntercept(int64(1), "denied", "deny", "人工拒绝执行").Return(false, nil).Once()
	requireKind(t, s.Decide(t.Context(), 1, "denied"), apperrors.Conflict)
	settings.EXPECT().SetSetting("intercept_enabled_tools", "[]").Return(nil).Once()
	require.NoError(t, s.SetToolConfig(t.Context(), nil))
	requireKind(t, s.SetJudgeConfig(t.Context(), dto.InterceptJudgeConfig{}), apperrors.Invalid)
	requireKind(t, s.SetJudgeConfig(t.Context(), dto.InterceptJudgeConfig{FailAction: "ask"}), apperrors.Invalid)
	s.store = nil
	_, err := s.ListRules(t.Context())
	requireKind(t, err, apperrors.Unavailable)
	usage, err := s.JudgeUsage(t.Context(), 30)
	require.NoError(t, err)
	require.NotNil(t, usage.Daily)
}
