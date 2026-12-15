package intercept

import (
	"errors"
	"testing"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	interceptruntime "github.com/Autumn-27/artex/internal/runtime/intercept"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestApprovalDecidedBeforeWaitRegistration(t *testing.T) {
	for _, allow := range []bool{true, false} {
		store := mocks.NewMockInterceptStore(t)
		state := &interceptruntime.State{}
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
func TestDecisionPublishesOnlyAfterCommit(t *testing.T) {
	store := mocks.NewMockInterceptStore(t)
	state := &interceptruntime.State{}
	e := &engine{store: store, state: state}
	ch := state.AddPending(7)
	defer state.RemovePending(7)
	failure := errors.New("commit failed")
	store.EXPECT().ResolveIntercept(int64(7), "allowed", "allow", "人工允许执行").Return(false, failure).Once()
	require.ErrorIs(t, e.Decide(7, true), failure)
	select {
	case <-ch:
		t.Fatal("failed write woke the waiting tool")
	default:
	}
	store.EXPECT().ResolveIntercept(int64(7), "denied", "deny", "人工拒绝执行").Return(true, nil).Once()
	require.NoError(t, e.Decide(7, false))
	require.False(t, <-ch)
}
