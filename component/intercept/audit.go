package intercept

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	interceptruntime "github.com/Autumn-27/artex/internal/runtime/intercept"
)

func auditFor(ctx context.Context, dec dto.InterceptDecision, input []byte, status string) *db.InterceptAudit {
	a := interceptruntime.Snapshot(ctx, input)
	a.InitialAction, a.InitialReason = dec.Action, dec.Message
	a.ModelFallback = dec.ModelFallback
	a.ModelInput, a.ModelInputDigest = dec.ModelInput, dec.ModelInputDigest
	a.RuleName, a.ConfigDigest, a.ProfileID = dec.RuleName, dec.ConfigDigest, dec.ProfileID
	a.ExecutionStatus = "not_started"
	if status == "allowed" {
		a.EffectiveAction, a.ExecutionStatus = "allow", "awaiting_result"
		if a.Correlation != "exact" {
			a.ExecutionStatus = "unknown"
		}
		// Keep the exact model input for EVERY model verdict, including automatic
		// allows. Raw audit history is not model input. Preserve the existing
		// lightweight allow-retention policy; render the saved input directly.
		a.UserMessage, a.UserTruncated = "", false
		a.Context, a.ContextTruncated = nil, false
	}
	if status == "denied" {
		a.EffectiveAction, a.ExecutionStatus = "deny", "not_executed"
	}
	return &a
}

func (i *engine) bindResult(ctx context.Context, id int64, audit *db.InterceptAudit) {
	if audit.Correlation != "exact" || audit.ToolUseID == "" {
		return
	}
	interceptruntime.BindResult(ctx, audit.ToolUseID, func(status, output string, cut bool) {
		_ = i.store.CompleteIntercept(id, audit.RunID, audit.ToolUseID, status, output, cut)
	})
}
