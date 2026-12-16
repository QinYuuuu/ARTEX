package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/requestid"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/artex/internal/taskid"
)

const (
	maxControlBatchIDs = 100
	maxWorkerMessage   = 4000
)

// Control pauses or resumes one task. The runtime keeps the pause/resume
// commit ordering; every failure keeps its original 409 semantics.
func (s *service) Control(ctx context.Context, id, action string) (dto.TaskControlResult, error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return dto.TaskControlResult{}, err
	}
	var out dto.TaskControlResult
	var err error
	switch action {
	case "pause":
		out, err = s.pause(id, taskruntime.PauseByUser)
	case "resume":
		out, err = s.resume(id)
	default:
		return dto.TaskControlResult{}, apperrors.New(apperrors.Invalid, "action must be pause|resume")
	}
	if err != nil {
		return dto.TaskControlResult{}, apperrors.New(apperrors.Conflict, err.Error())
	}
	return out, nil
}

// PauseByOrchestrator preserves the tool-specific execution cancellation cause.
func (s *service) PauseByOrchestrator(id string) error {
	_, err := s.pause(id, taskruntime.PauseByOrchestrator)
	return err
}

func (s *service) pause(id string, cause taskruntime.PauseCause) (dto.TaskControlResult, error) {
	err := s.scheduler.CommitPause(id, cause)
	switch {
	case errors.Is(err, taskruntime.ErrTaskTerminal):
		return dto.TaskControlResult{}, errors.New("终态任务不能执行暂停")
	case errors.Is(err, taskruntime.ErrTaskAlreadyPaused):
		return dto.TaskControlResult{}, errors.New("任务已经暂停")
	case err != nil:
		return dto.TaskControlResult{}, err
	}
	log.Printf("[task] #%s 已暂停", id)
	return dto.TaskControlResult{ID: id, Paused: true, Status: "paused"}, nil
}

func (s *service) resume(id string) (dto.TaskControlResult, error) {
	queued, err := s.scheduler.ResumePaused(id)
	switch {
	case errors.Is(err, taskruntime.ErrTaskTerminal):
		return dto.TaskControlResult{}, errors.New("终态任务不能执行继续")
	case errors.Is(err, taskruntime.ErrTaskNotPaused):
		return dto.TaskControlResult{}, errors.New("仅已暂停的任务可以继续")
	case err != nil:
		return dto.TaskControlResult{}, err
	}
	status := "running"
	if queued {
		status = "queued"
	}
	log.Printf("[task] #%s 已继续", id)
	return dto.TaskControlResult{ID: id, Queued: queued, Status: status}, nil
}

// ControlBatch applies the same single-task operation per id and reports each
// failure without aborting the batch, matching the legacy per-item contract.
func (s *service) ControlBatch(ctx context.Context, in dto.TaskControlBatchInput) (dto.TaskControlBatchResult, error) {
	if in.Action != "pause" && in.Action != "resume" {
		return dto.TaskControlBatchResult{}, apperrors.New(apperrors.Invalid, "action must be pause|resume")
	}
	parsed := taskid.NormalizeBatch(in.TaskIDs)
	if len(parsed) == 0 || len(parsed) > maxControlBatchIDs {
		return dto.TaskControlBatchResult{}, apperrors.New(apperrors.Invalid, "task_ids 数量必须为 1-100")
	}
	items := make([]dto.TaskControlBatchItem, 0, len(parsed))
	for _, entry := range parsed {
		item := dto.TaskControlBatchItem{ID: entry.ID}
		if !entry.Valid {
			item.Error = "bad task id"
		} else {
			result, err := s.Control(ctx, entry.ID, in.Action)
			if err != nil {
				item.Error = err.Error()
			} else {
				item.OK, item.Status, item.Queued = true, result.Status, result.Queued
			}
		}
		items = append(items, item)
	}
	return dto.TaskControlBatchResult{Items: items}, nil
}

// PrepareControlIntent takes the operation barrier before the handler parses
// the intent id or decodes the body, preserving the legacy 409 precedence.
func (s *service) PrepareControlIntent(ctx context.Context, id string) (func(), error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return nil, err
	}
	release, ok := s.engine.BeginOperation(id)
	if !ok {
		return nil, apperrors.New(apperrors.Conflict, "任务正在删除，无法控制意图")
	}
	return release, nil
}

// ControlIntent applies one action to an already-parsed intent id.
func (s *service) ControlIntent(ctx context.Context, id string, iid int64, in dto.IntentControlInput) (dto.IntentControlResult, error) {
	if in.Action != "pause" && in.Action != "resume" && in.Action != "cancel" {
		return dto.IntentControlResult{}, apperrors.New(apperrors.Invalid, "action must be pause|resume|cancel")
	}
	out, err := s.controlIntent(ctx, id, iid, in.Action, in.Reason, in.Mode)
	if err != nil {
		return dto.IntentControlResult{}, apperrors.New(apperrors.Conflict, err.Error())
	}
	return out, nil
}

func (s *service) controlIntent(ctx context.Context, id string, iid int64, action, reason, mode string) (dto.IntentControlResult, error) {
	out := dto.IntentControlResult{ID: iid}
	expID, ok := s.registry.ExplorationID(id)
	if !ok {
		return out, fmt.Errorf("task not found")
	}
	if err := s.requireNodes(); err != nil {
		return out, err
	}
	node, err := s.nodes.GetNode(expID, iid)
	if err != nil {
		return out, err
	}
	if node == nil {
		if inherited, sourceErr := s.nodes.GetNodeWithSources(expID, iid); sourceErr == nil && inherited != nil && inherited.Inherited {
			return out, fmt.Errorf("继承意图为只读，不能控制")
		}
		return out, fmt.Errorf("intent not found")
	}
	if node.Kind != db.KindIntent {
		return out, fmt.Errorf("node is not an intent")
	}
	switch action {
	case "pause":
		if node.State != "running" {
			return out, fmt.Errorf("仅运行中的意图可以暂停")
		}
		if err := s.engine.ControlWork(ctx, iid, "pause"); err != nil {
			return out, err
		}
		out.State = "paused"
	case "resume":
		if node.State != "paused" {
			return out, fmt.Errorf("仅已暂停的意图可以恢复")
		}
		changed, err := s.nodes.CompareAndSetIntentState(expID, iid, "paused", "open")
		if err != nil {
			return out, err
		}
		if !changed {
			return out, fmt.Errorf("%w: 意图不再是 paused 状态", db.ErrIntentStateConflict)
		}
		s.registry.Notify(id)
		out.State = "open"
	case "cancel":
		// 删除支持两种模式:
		//   soft(默认,假删除):意图停到 state='deleted'、删除原因记入 delete_reason 字段,
		//     保留意图节点与全部产出/血缘,不再在图上另挂 fact。
		//   hard(真删除):物理删除该意图及"仅由它支撑"的独占子孙节点(级联到叶子),避免留下
		//     孤立数据;共享节点、goal、任务根事实保留。
		// 两种模式都用 cancelled 触发告知 planner(意图内容 + 删除原因),让它据此重规划。
		if node.State != "running" && node.State != "paused" && node.State != "open" {
			return out, fmt.Errorf("仅待领/运行中/已暂停的意图可以删除")
		}
		reason = strings.TrimSpace(reason)
		if reason == "" {
			return out, fmt.Errorf("请填写删除原因")
		}
		if node.State == "running" {
			if err := s.engine.ControlWork(ctx, iid, "cancel"); err != nil {
				return out, err
			}
		}
		summary := intentSummaryOf(node)
		if mode == "hard" {
			cleanup, err := s.nodes.CancelIntent(expID, iid)
			if err != nil {
				return out, err
			}
			out.Deleted = &dto.IntentCleanup{
				Intents: cleanup.Intents, Facts: cleanup.Facts,
				Findings: cleanup.Findings, Activities: cleanup.Activities,
			}
			out.State = "" // 节点已删除,前端据 Deleted 从列表移除
		} else {
			if _, err := s.nodes.SoftDeleteIntent(expID, iid, reason); err != nil {
				return out, err
			}
			out.State = db.StateIntentDeleted
		}
		s.side.CancelWorker(id, expID, iid)
		s.engine.NotifyCancelled(id, iid, summary, reason)
	default:
		return out, fmt.Errorf("action must be pause|resume|cancel")
	}
	return out, nil
}

// intentSummaryOf 取意图 payload 里的 summary,供删除通知在意图节点消失(真删除)前留档。
func intentSummaryOf(n *db.Node) string {
	if n == nil {
		return ""
	}
	var p map[string]any
	if json.Unmarshal(n.Payload, &p) == nil {
		if s, ok := p["summary"].(string); ok {
			return s
		}
	}
	return ""
}

// RerunIntent parses the intent id before taking the barrier, matching the
// legacy error precedence. Only a parse failure is a 400; non-positive ids
// continue to the store follow-up like the legacy handler.
func (s *service) RerunIntent(ctx context.Context, id, iidRaw string) (dto.IntentRerunResult, error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return dto.IntentRerunResult{}, err
	}
	iid, err := strconv.ParseInt(iidRaw, 10, 64)
	if err != nil {
		return dto.IntentRerunResult{}, apperrors.New(apperrors.Invalid, "bad intent id")
	}
	release, ok := s.engine.BeginOperation(id)
	if !ok {
		return dto.IntentRerunResult{}, apperrors.New(apperrors.Conflict, "任务正在删除，无法重跑意图")
	}
	defer release()
	expID, err := s.nodeExplorationID(id)
	if err != nil {
		return dto.IntentRerunResult{}, err
	}
	before, err := s.nodes.GetNode(expID, iid)
	if err != nil {
		return dto.IntentRerunResult{}, err
	}
	reopened, err := s.nodes.ReopenIntent(expID, iid)
	if err != nil {
		return dto.IntentRerunResult{}, err
	}
	if !reopened {
		return dto.IntentRerunResult{}, apperrors.New(apperrors.Conflict, "该意图不是可重跑状态(仅 blocked/exhausted/stopped 可重跑)")
	}
	queued, err := s.scheduler.Admit(id, "resume")
	if err != nil {
		if rollbackErr := restoreRerunIntent(s.nodes, expID, before); rollbackErr != nil {
			err = fmt.Errorf("%w; restore intent %d after admission failure: %v", err, iid, rollbackErr)
		}
		return dto.IntentRerunResult{}, err
	}
	log.Printf("[task] #%s 意图 #%d 已重开(重跑)", id, iid)
	return dto.IntentRerunResult{ID: id, Reopened: iid, Queued: queued}, nil
}

// RerunBlocked reopens every blocked intent of one task.
func (s *service) RerunBlocked(ctx context.Context, id string) (dto.IntentRerunResult, error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return dto.IntentRerunResult{}, err
	}
	release, ok := s.engine.BeginOperation(id)
	if !ok {
		return dto.IntentRerunResult{}, apperrors.New(apperrors.Conflict, "任务正在删除，无法重跑意图")
	}
	defer release()
	expID, err := s.nodeExplorationID(id)
	if err != nil {
		return dto.IntentRerunResult{}, err
	}
	intents, err := s.nodes.ListByKind(expID, db.KindIntent, 1000000)
	if err != nil {
		return dto.IntentRerunResult{}, err
	}
	before := make([]*db.Node, 0)
	for _, intent := range intents {
		if intent.State == "blocked" {
			copy := *intent
			before = append(before, &copy)
		}
	}
	n, err := s.nodes.ReopenBlockedIntents(expID)
	if err != nil {
		return dto.IntentRerunResult{}, err
	}
	queued := false
	if n > 0 {
		queued, err = s.scheduler.Admit(id, "resume")
		if err != nil {
			rollbackErrors := make([]string, 0)
			for _, intent := range before {
				if rollbackErr := restoreRerunIntent(s.nodes, expID, intent); rollbackErr != nil {
					rollbackErrors = append(rollbackErrors, fmt.Sprintf("intent %d: %v", intent.ID, rollbackErr))
				}
			}
			if len(rollbackErrors) > 0 {
				err = fmt.Errorf("%w; restore blocked intents after admission failure: %s", err, strings.Join(rollbackErrors, "; "))
			}
			return dto.IntentRerunResult{}, err
		}
		log.Printf("[task] #%s 批量重开 %d 条 blocked 意图", id, n)
	}
	return dto.IntentRerunResult{ID: id, Reopened: n, Queued: queued}, nil
}

// restoreRerunIntent rewinds one intent after admission fails so a rejected
// rerun keeps its persisted state and blocked reason.
func restoreRerunIntent(store db.ExplorationNodeStore, expID int64, before *db.Node) error {
	if store == nil || before == nil {
		return fmt.Errorf("missing intent rollback snapshot")
	}
	if before.State == "blocked" && before.BlockedReason != "" {
		return store.SetIntentBlockedReason(expID, before.ID, before.BlockedReason)
	}
	return store.SetIntentState(expID, before.ID, before.State)
}

// SendWorkerMessage validates the human message, checks the task lifecycle and
// intent state, then starts the detached intent.
func (s *service) SendWorkerMessage(ctx context.Context, id string, iid int64, in dto.WorkerMessageInput) (dto.WorkerMessageResult, error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return dto.WorkerMessageResult{}, err
	}
	message := strings.TrimSpace(in.Message)
	if message == "" {
		return dto.WorkerMessageResult{}, apperrors.New(apperrors.Invalid, "消息不能为空")
	}
	if utf8.RuneCountInString(message) > maxWorkerMessage {
		return dto.WorkerMessageResult{}, apperrors.New(apperrors.Invalid, "消息不能超过 4000 个字符")
	}
	requestID := strings.TrimSpace(in.RequestID)
	if !requestid.Valid(requestID) {
		return dto.WorkerMessageResult{}, apperrors.New(apperrors.Invalid, "request_id 必须是 1-128 位字母、数字、-、_、. 或 :")
	}
	if err := s.engine.WorkerGate(id); err != nil {
		return dto.WorkerMessageResult{}, err
	}
	expID, ok := s.registry.ExplorationID(id)
	if !ok {
		return dto.WorkerMessageResult{}, apperrors.New(apperrors.NotFound, "task not found")
	}
	if err := s.requireNodes(); err != nil {
		return dto.WorkerMessageResult{}, err
	}
	node, err := s.nodes.GetNode(expID, iid)
	if err != nil {
		return dto.WorkerMessageResult{}, err
	}
	if node == nil {
		if inherited, sourceErr := s.nodes.GetNodeWithSources(expID, iid); sourceErr == nil && inherited != nil && inherited.Inherited {
			return dto.WorkerMessageResult{}, apperrors.New(apperrors.Conflict, "继承意图为只读，不能发送 Worker 消息")
		}
		return dto.WorkerMessageResult{}, apperrors.New(apperrors.NotFound, "intent not found")
	}
	if node.Kind != db.KindIntent {
		return dto.WorkerMessageResult{}, apperrors.New(apperrors.Conflict, "node is not an intent")
	}
	if node.State != "paused" {
		return dto.WorkerMessageResult{}, apperrors.New(apperrors.Conflict, "仅已暂停的 Worker 可以发送消息，请先暂停")
	}
	agentMessage := message
	if s.mentions != nil {
		agentMessage, err = s.mentions.Compose(ctx, message)
		if err != nil {
			var app *apperrors.Error
			if errors.As(err, &app) && app.Kind == apperrors.Invalid {
				return dto.WorkerMessageResult{}, app
			}
			return dto.WorkerMessageResult{}, err
		}
	}
	if err := s.engine.RunDetachedIntent(ctx, id, iid, requestID, message, agentMessage); err != nil {
		if errors.Is(err, db.ErrIntentStateConflict) {
			return dto.WorkerMessageResult{}, apperrors.New(apperrors.Conflict, err.Error())
		}
		return dto.WorkerMessageResult{}, err
	}
	return dto.WorkerMessageResult{ID: iid, State: "running", Accepted: true, RequestID: requestID}, nil
}
