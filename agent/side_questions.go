package agent

import (
	"context"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	"github.com/Autumn-27/norma/agentcore"
)

func attachSideCapture(ctx context.Context, opts *agentcore.Options) context.Context {
	ri := RunInfoFrom(ctx)
	p := dto.SideQuestionParent{TaskID: ri.TaskID, ExplorationID: ri.ExplorationID, IntentID: ri.IntentID}
	if strings.HasPrefix(ri.SessionID, "conv-") {
		p.ConversationID, _ = strconv.ParseInt(strings.TrimPrefix(ri.SessionID, "conv-"), 10, 64)
	}
	if p.ConversationID == 0 && (p.TaskID == 0 || p.ExplorationID == 0) {
		return ctx
	}
	ctx, opts.Deps = sideruntime.AttachCapture(ctx, p, opts.Deps, opts.Provider)
	return ctx
}
