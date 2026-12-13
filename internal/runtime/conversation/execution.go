package conversation

import (
	"context"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

// Activity is the runtime-owned subset of one conversation step. The component
// converts it to the persistence representation.
type Activity struct {
	Worker           string
	Kind             string
	Tool             string
	ToolUseID        string
	IsError          bool
	Summary          string
	Detail           string
	InputTokens      *int
	OutputTokens     *int
	CacheReadTokens  *int
	CacheWriteTokens *int
}

// ChatRunner executes one conversation turn with an already-resolved model.
type ChatRunner interface {
	Chat(ctx context.Context, agentKey, sessionID, message string, attachments []dto.ChatAttachment,
		maxTurns int, maxDuration time.Duration, webSearch bool, emit func(Activity)) error
}

// Admission reserves an application-lifecycle slot before a run starts.
type Admission interface {
	Begin(context.Context) (context.Context, func(), bool)
}

// Execution exposes the live effects a conversation turn needs. The runtime
// module owns admission and turn state. The adapter resolves a cached agent
// through the model runtime and runs the actual model call.
type Execution interface {
	Admission
	// Runner resolves the live runner for a conversation, reusing the owner's
	// cache. The error is the user-facing reason the model is unavailable.
	Runner(dto.Conversation) (ChatRunner, error)
}

// Start registers cancellation and reserves an application-lifecycle slot before
// launching execute. The caller has already marked the conversation busy and
// must supply the application context, independently of the HTTP request.
// Rejected work releases the busy marker without invoking execute.
func (s *State) Start(parent context.Context, admission Admission, id int64, execute func(context.Context)) bool {
	ctx, finish, ok := s.begin(parent, admission, id)
	if !ok {
		return false
	}
	go func() {
		defer finish()
		execute(ctx)
	}()
	return true
}

// Run uses the same registration and cleanup as Start, but returns only after
// execute and its cleanup finish. Both entry points borrow the owner's
// admission; neither creates or closes shared application resources.
func (s *State) Run(parent context.Context, admission Admission, id int64, execute func(context.Context)) bool {
	ctx, finish, ok := s.begin(parent, admission, id)
	if !ok {
		return false
	}
	defer finish()
	execute(ctx)
	return true
}

func (s *State) begin(parent context.Context, admission Admission, id int64) (context.Context, func(), bool) {
	ctx, cancel := context.WithCancelCause(parent)
	s.SetCancel(id, cancel)
	ctx, release, ok := admission.Begin(ctx)
	if !ok {
		s.Finish(id, cancel, apperrors.AbortChatTurnFinished)
		return nil, nil, false
	}
	return ctx, func() {
		// The application may release shared resources as soon as release returns.
		// Clear admission only after execute's final writes and deferred cleanup.
		defer release()
		s.Finish(id, cancel, apperrors.AbortChatTurnFinished)
	}, true
}
