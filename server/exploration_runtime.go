package server

import (
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	explorationcompat "github.com/Autumn-27/artex/internal/compat/exploration"
)

// explorationRuntime publishes task lookup, the activity subscription and the
// narrow task operations used by finding follow-ups. The Manager, Engine,
// broadcaster and chat runner keep ownership of their state; this adapter is
// removed when those modules migrate.
func (s *Server) explorationRuntime() explorationcompat.Bindings {
	return explorationcompat.Bindings{
		IsDeletingFunc: func(id string) bool { return s.engine.IsDeleting(id) },
		TaskStatusFunc: func(id string) (string, bool) {
			if s.engine == nil || s.m == nil {
				return "", false
			}
			t, ok := s.m.Task(id)
			if !ok {
				return "", false
			}
			return s.resolvedTaskStatus(t), true
		},
		ResolveTaskFunc: func(id string) (dto.ExplorationTask, bool) {
			if s.m == nil {
				return dto.ExplorationTask{}, false
			}
			task := s.m.ResolveTask(id)
			if task == nil {
				return dto.ExplorationTask{}, false
			}
			return dto.ExplorationTask{ID: task.ID, ExplorationID: task.Store.ID(), Description: task.Description, SourceTaskIDs: task.lifecycleSnapshot().SourceTaskIDs}, true
		},
		SubscribeFunc: func(id string) (<-chan db.Activity, func()) { return s.engine.Broadcaster().Subscribe(id) },
		TaskWorkFunc: func(id string) (explorationcompat.TaskWork, bool) {
			if s.m == nil {
				return nil, false
			}
			t, ok := s.m.Task(id)
			if !ok || t == nil {
				return nil, false
			}
			return &findingFollowUp{server: s, task: t}, true
		},
		ChatAvailabilityFunc: func() (bool, string) {
			if s.resolveChatAgent(&db.Conversation{AgentKey: db.FindingRetestAgentKey}) != nil {
				return true, ""
			}
			return false, s.chatUnavailableReason()
		},
		StoppingFunc: func() bool { return s.ctx != nil && s.ctx.Err() != nil },
		StartConversationFunc: func(c dto.Conversation, message string) {
			conversation := conversationRecord(c)
			busyKey := s.convBusyKey(conversation.ID)
			s.chatMu.Lock()
			s.chatBusy[busyKey] = true
			s.chatMu.Unlock()
			s.runConversation(conversation, message, busyKey)
		},
	}
}

// findingFollowUp forwards one request's follow-up operations to its task. It
// holds no state beyond the committed audit row so the component can publish
// exactly what the task store committed.
type findingFollowUp struct {
	server    *Server
	task      *Task
	committed *db.Activity
}

func (w *findingFollowUp) BeginOperation() (func(), bool) {
	if w.server.engine == nil || !w.server.engine.beginTaskOperation(w.task.ID) {
		return nil, false
	}
	return func() { w.server.engine.decInflight(w.task.ID) }, true
}

func (w *findingFollowUp) AddFindingFollowUpIntent(findingID, nodeID int64, description string, audit dto.Activity) (int64, error) {
	intentID, committed, err := w.task.Store.AddFindingFollowUpIntent(findingID, nodeID, description, activityRecord(audit))
	if err != nil {
		return 0, err
	}
	w.committed = &committed
	return intentID, nil
}

func (w *findingFollowUp) DiscardOpenIntent(intentID int64) error {
	return w.task.Store.DiscardOpenIntent(intentID)
}

func (w *findingFollowUp) AdmitFollowUp() (bool, error) {
	return w.server.admitTask(w.task, "resume")
}

func (w *findingFollowUp) PublishFollowUp() {
	if w.committed == nil || w.server.engine == nil {
		return
	}
	w.server.engine.Broadcaster().Publish(w.task.ID, *w.committed)
}

func (w *findingFollowUp) Touch() {
	if w.server.engine != nil {
		w.server.engine.touch(w.task.ID)
	}
}

func (w *findingFollowUp) IntentState(intentID int64) (string, bool) {
	node, err := w.task.Store.GetNode(intentID)
	if err != nil || node == nil {
		return "", false
	}
	return node.State, true
}

// activityRecord converts the transport-independent audit value back to the
// record consumed by the task store. Only caller-authored fields are set; the
// store assigns the committed row's id, node and timestamp.
func activityRecord(a dto.Activity) db.Activity {
	r := db.Activity{
		Worker:           a.Worker,
		Kind:             a.Kind,
		Tool:             a.Tool,
		ToolUseID:        a.ToolUseID,
		IsError:          a.IsError,
		Summary:          a.Summary,
		Detail:           a.Detail,
		Metadata:         a.Metadata,
		InputTokens:      a.InputTokens,
		OutputTokens:     a.OutputTokens,
		CacheReadTokens:  a.CacheReadTokens,
		CacheWriteTokens: a.CacheWriteTokens,
		MainSeg:          a.MainSeg,
	}
	if id, err := strconv.ParseInt(a.IntentID, 10, 64); err == nil && id > 0 {
		r.NodeID = &id
	}
	return r
}
