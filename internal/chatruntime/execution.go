package chatruntime

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
)

// Activity is the runtime-owned subset of a main-agent activity record. The
// server adapter converts it to the persistence and broadcast representation.
type Activity struct {
	Worker  string
	Kind    string
	Summary string
	Detail  string
	IsError bool
	MainSeg int
}

// Sender runs one detached main-agent turn for a task. Implementations own the
// live task handle, provider selection and per-step activity emission.
type Sender interface {
	Run(ctx context.Context, seg int, message string, attachments []dto.ChatAttachment) error
}

// Execution exposes the live application effects needed to start a chat turn.
// The chat runtime owns turn admission and cancellation; implementations own
// the live task handle, agent construction and activity side effects.
type Execution interface {
	// BeginTurn reserves an application-lifecycle slot for the detached turn.
	BeginTurn() (context.Context, func(), bool)
	// MainSegment returns the conversation segment selected for the task.
	MainSegment(taskID string) int
	// EmitActivity appends a human, fallback or error record for the task.
	EmitActivity(taskID string, activity Activity)
	// MainAgent returns a sender when the task can resolve a main-agent model.
	MainAgent(taskID string) (Sender, bool)
	// Fallback handles a no-LLM human-steering command.
	Fallback(taskID, message string) (string, error)
}
