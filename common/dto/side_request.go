package dto

import (
	"fmt"
	"time"

	"github.com/Autumn-27/norma/llm"
)

type SideQuestionParent struct {
	ConversationID int64 `json:"conversation_id,omitempty"`
	TaskID         int64 `json:"task_id,omitempty"`
	ExplorationID  int64 `json:"exploration_id,omitempty"`
	IntentID       int64 `json:"intent_id,omitempty"`
}

func (p SideQuestionParent) Key() string {
	if p.ConversationID > 0 {
		return fmt.Sprintf("conv-%d", p.ConversationID)
	}
	if p.IntentID > 0 {
		return fmt.Sprintf("task-%d-exp-%d-worker-i%d", p.TaskID, p.ExplorationID, p.IntentID)
	}
	return fmt.Sprintf("task-%d-exp-%d-main", p.TaskID, p.ExplorationID)
}

// SideQuestionModel contains only configuration identity, never credentials or proxy URLs.
type SideQuestionModel struct {
	ProfileID    int64  `json:"profile_id"`
	Name         string `json:"name"`
	Format       string `json:"format"`
	Model        string `json:"model"`
	Identity     string `json:"identity"`
	Streaming    bool   `json:"streaming"`
	WindowTokens int    `json:"window_tokens"`
}

type SideQuestionSnapshot struct {
	Parent     SideQuestionParent    `json:"parent"`
	RunID      int64                 `json:"run_id"`
	Version    int64                 `json:"version"`
	CapturedAt time.Time             `json:"captured_at"`
	Model      SideQuestionModel     `json:"model"`
	Request    llm.CompletionRequest `json:"request"`
}

type SideQuestionContextInfo struct {
	Phase                string `json:"phase,omitempty"`
	RecentExchanges      int    `json:"recent_exchanges"`
	HistorySummarized    bool   `json:"history_summarized"`
	SnapshotSummarized   bool   `json:"snapshot_summarized"`
	EstimatedInputTokens int    `json:"estimated_input_tokens,omitempty"`
	InputBudget          int    `json:"input_budget,omitempty"`
	OutputTokens         int    `json:"output_tokens,omitempty"`
	OverflowRetried      bool   `json:"overflow_retried,omitempty"`
}

type SideRequest struct {
	ID         string                  `json:"id"`
	SessionKey string                  `json:"-"`
	ClientID   string                  `json:"client_request_id"`
	Generation int64                   `json:"-"`
	Question   string                  `json:"question"`
	Answer     string                  `json:"answer"`
	Status     string                  `json:"status"`
	Error      string                  `json:"error,omitempty"`
	Model      SideQuestionModel       `json:"model"`
	SnapshotAt time.Time               `json:"snapshot_at"`
	CreatedAt  time.Time               `json:"created_at"`
	Sequence   int64                   `json:"sequence"`
	Usage      llm.Usage               `json:"usage"`
	Ordinal    int64                   `json:"ordinal"`
	Context    SideQuestionContextInfo `json:"context"`
}

func (e SideRequest) Running() bool { return e.Status == "running" }

// SideRequestParentRef carries parsed identifiers and the original task registry key.
type SideRequestParentRef struct {
	Kind     string
	ID       int64
	TaskKey  string
	IntentID int64
}

// SideRequestContext is a value snapshot prepared before reading the POST body.
// It preserves parent checks and checkpoint lookup order without exposing runtime handles.
type SideRequestContext struct {
	Parent   SideQuestionParent
	Snapshot *SideQuestionSnapshot
}

type SideRequestInput struct {
	Question string
	ClientID string
}

type SideRequestSubmission struct {
	Request *SideRequest
	Reused  bool
}

type SideRequestSnapshotInfo struct {
	CapturedAt time.Time         `json:"captured_at"`
	Model      SideQuestionModel `json:"model"`
	Available  bool              `json:"available"`
	Reason     string            `json:"reason"`
}

type SideRequestHistory struct {
	Items      []SideRequest            `json:"items"`
	Current    *SideRequest             `json:"current"`
	NextCursor int64                    `json:"next_cursor"`
	Snapshot   *SideRequestSnapshotInfo `json:"snapshot"`
}

// SideQuestionMemory is independent of the main snapshot. Through is a persisted ordinal,
// not an array offset; restart, pagination and failed requests cannot shift it.
type SideQuestionMemory struct {
	History         string `json:"history,omitempty"`
	Through         int64  `json:"through,omitempty"`
	SnapshotKey     string `json:"snapshot_key,omitempty"`
	SnapshotSummary string `json:"snapshot_summary,omitempty"`
	TailStart       int    `json:"tail_start,omitempty"`
}
