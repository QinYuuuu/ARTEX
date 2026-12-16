package guard

import (
	"testing"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime/intercept"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestHookDelegatesPolicyAndPreservesBlockReason(t *testing.T) {
	for _, allowed := range []bool{true, false} {
		policy := mocks.NewMockInterceptPolicy(t)
		ctx := t.Context()
		input := []byte(`{"path":"fixture.txt"}`)
		policy.EXPECT().Check(ctx, "Read", input).Return(dto.InterceptCheck{Allowed: allowed, Reason: "需要人工确认"}).Once()
		g := NewWithInterceptor(policy)
		blocked, reason, _ := g.Hooks().PreToolUse(ctx, "Read", input)
		require.Equal(t, !allowed, blocked)
		if !allowed {
			require.Equal(t, systemBlockMessage("需要人工确认"), reason)
			require.Equal(t, "block", g.Audit()[1].Action)
		} else {
			require.Len(t, g.Audit(), 1)
		}
	}
}
