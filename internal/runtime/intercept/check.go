package intercept

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
)

// Policy is used by the pre-tool hook for both task and conversation agents.
type Policy interface {
	Check(context.Context, string, []byte) dto.InterceptCheck
}

// Control exposes only the operations needed by the management component.
type Control interface {
	Invalidate()
	ResolvePending(int64, bool)
	GetEnabledTools() ([]string, error)
	GetJudgeConfig() dto.InterceptJudgeConfig
}

// The hook and the management API share one engine for each binding.
func Lookup(cfg *config.Config) (Control, error) {
	e, err := lookup(cfg)
	if err != nil {
		return nil, err
	}
	return e, nil
}

func (i *engine) Invalidate()                         { i.state.Invalidate() }
func (i *engine) ResolvePending(id int64, allow bool) { i.state.ResolvePending(id, allow) }

func LookupPolicy(cfg *config.Config) (Policy, error) {
	e, err := lookup(cfg)
	if err != nil {
		return nil, err
	}
	return e, nil
}

// Check completes the policy and approval workflow before the hook executes a tool.
func (i *engine) Check(ctx context.Context, tool string, input []byte) dto.InterceptCheck {
	if i.store == nil || !i.IsToolEnabled(tool) {
		return dto.InterceptCheck{Allowed: true}
	}
	ctx = WithCall(ctx, tool, input)
	dec, matched := i.Match(tool, input)
	if !matched {
		var judged bool
		dec, judged = i.Judge(ctx, tool, input)
		if !judged {
			return dto.InterceptCheck{Allowed: true}
		}
	}
	convID := ConvIDFromContext(ctx)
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
