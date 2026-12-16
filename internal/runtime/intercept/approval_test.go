package intercept

import (
	"testing"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestApprovalDecidedBeforeWaitRegistration(t *testing.T) {
	for _, allow := range []bool{true, false} {
		store := mocks.NewMockInterceptStore(t)
		state := &State{}
		e := &engine{store: store, state: state}
		input := []byte(`{}`)
		store.EXPECT().CreateInterceptPending(int64(0), int64(0), "", "", "Read", input, "review", mock.Anything).Return(int64(7), nil).Once()
		status := "denied"
		if allow {
			status = "allowed"
		}
		store.EXPECT().GetInterceptDetail(int64(7)).Return(&db.InterceptDetail{InterceptApprovalRow: db.InterceptApprovalRow{InterceptPending: db.InterceptPending{Status: status}}}, nil).Once()
		require.Equal(t, allow, e.HandleAsk(t.Context(), 0, dto.InterceptDecision{Action: "ask", Message: "review"}, "Read", input))
	}
}

func TestPolicySharesInvalidationAndCompletesExactAudit(t *testing.T) {
	store := mocks.NewMockInterceptStore(t)
	settings := mocks.NewMockSettingsStore(t)
	state := &State{}
	policy := &engine{store: store, settings: settings, state: state}
	control := &engine{state: state}
	rule := db.InterceptRule{ID: 42, Enabled: true, MatchTarget: "tool_name", MatchType: "regex", Pattern: "^Read$", Action: "allow", Message: "approved"}
	store.EXPECT().ListInterceptRules().Return([]db.InterceptRule{rule}, nil).Once()
	settings.EXPECT().GetSetting("intercept_enabled_tools").Return(`["Read"]`, true, nil).Twice()
	input := []byte(`{"name":"file"}`)
	ctx, trace := WithTrace(WithConvID(t.Context(), 7), "user", nil)
	trace.Start("tool-1", "Read", input)
	store.EXPECT().CreateDecidedIntercept(rule.ID, int64(7), "", "", "Read", input, "allowed", "approved", mock.MatchedBy(func(a []*db.InterceptAudit) bool {
		return len(a) == 1 && a[0].ToolUseID == "tool-1" && a[0].ExecutionStatus == "awaiting_result"
	})).Return(int64(99), nil).Once()
	require.True(t, policy.Check(ctx, "Read", input).Allowed)
	require.True(t, policy.Check(ctx, "Other", input).Allowed)
	control.Invalidate()
	rule.Action, rule.Message = "deny", "blocked"
	store.EXPECT().ListInterceptRules().Return([]db.InterceptRule{rule}, nil).Once()
	store.EXPECT().CreateDecidedIntercept(rule.ID, int64(7), "", "", "Read", input, "denied", "blocked", mock.Anything).Return(int64(100), nil).Once()
	require.Equal(t, dto.InterceptCheck{Reason: "blocked"}, policy.Check(ctx, "Read", input))
	store.EXPECT().CompleteIntercept(int64(99), trace.runID, "tool-1", "succeeded", "result", false).Return(nil).Once()
	trace.Complete("tool-1", "result", false)
	trace.Finish()
}
