package intercept

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
	interceptruntime "github.com/Autumn-27/artex/internal/runtime/intercept"
)

// Check completes the policy and approval workflow before the hook executes a tool.
func (s *service) Check(ctx context.Context, tool string, input []byte) dto.InterceptCheck {
	i := s.engine
	if s.store == nil || !i.IsToolEnabled(tool) {
		return dto.InterceptCheck{Allowed: true}
	}
	ctx = interceptruntime.WithCall(ctx, tool, input)
	dec, matched := i.Match(tool, input)
	if !matched {
		var judged bool
		dec, judged = i.Judge(ctx, tool, input)
		if !judged {
			return dto.InterceptCheck{Allowed: true}
		}
	}
	convID := interceptruntime.ConvIDFromContext(ctx)
	switch dec.Action {
	case "deny":
		i.Log(ctx, convID, dec, tool, input, "denied")
		return dto.InterceptCheck{Reason: dec.Message}
	case "allow":
		i.Log(ctx, convID, dec, tool, input, "allowed")
	case "ask":
		if ctx.Err() != nil {
			return dto.InterceptCheck{Reason: "工作已取消，平台安全管控阻止执行"}
		}
		if !i.HandleAsk(ctx, convID, dec, tool, input) {
			return dto.InterceptCheck{Reason: "人工审批未通过（用户拒绝或审批超时）"}
		}
	}
	return dto.InterceptCheck{Allowed: true}
}
