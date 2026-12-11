package tasks

import (
	"context"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/internal/requestid"
	"github.com/Autumn-27/artex/internal/taskid"
)

const (
	maxControlBatchIDs = 100
	maxWorkerMessage   = 4000
)

// Control pauses or resumes one task. The runtime owner keeps the pause/resume
// commit ordering; every failure keeps its original 409 semantics.
func (s *service) Control(ctx context.Context, id, action string) (dto.TaskControlResult, error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return dto.TaskControlResult{}, err
	}
	if action != "pause" && action != "resume" {
		return dto.TaskControlResult{}, apperrors.New(apperrors.Invalid, "action must be pause|resume")
	}
	out, err := s.runtime.ControlTask(id, action)
	if err != nil {
		return dto.TaskControlResult{}, apperrors.New(apperrors.Conflict, err.Error())
	}
	return out, nil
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
		switch {
		case !entry.Valid:
			item.Error = "bad task id"
		case !s.runtime.TaskExists(entry.ID):
			item.Error = "task not found"
		default:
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
	release, ok := s.runtime.BeginOperation(id)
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
	out, err := s.runtime.ControlIntent(ctx, id, iid, in.Action, in.Reason, in.Mode)
	if err != nil {
		return dto.IntentControlResult{}, apperrors.New(apperrors.Conflict, err.Error())
	}
	return out, nil
}

// RerunIntent parses the intent id before taking the barrier, matching the
// legacy error precedence. Only a parse failure is a 400; non-positive ids
// continue to the store/goal check like the legacy handler.
func (s *service) RerunIntent(ctx context.Context, id, iidRaw string) (dto.IntentRerunResult, error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return dto.IntentRerunResult{}, err
	}
	iid, err := strconv.ParseInt(iidRaw, 10, 64)
	if err != nil {
		return dto.IntentRerunResult{}, apperrors.New(apperrors.Invalid, "bad intent id")
	}
	release, ok := s.runtime.BeginOperation(id)
	if !ok {
		return dto.IntentRerunResult{}, apperrors.New(apperrors.Conflict, "任务正在删除，无法重跑意图")
	}
	defer release()
	return s.runtime.RerunIntent(ctx, id, iid)
}

// RerunBlocked reopens every blocked intent of one task.
func (s *service) RerunBlocked(ctx context.Context, id string) (dto.IntentRerunResult, error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return dto.IntentRerunResult{}, err
	}
	release, ok := s.runtime.BeginOperation(id)
	if !ok {
		return dto.IntentRerunResult{}, apperrors.New(apperrors.Conflict, "任务正在删除，无法重跑意图")
	}
	defer release()
	return s.runtime.RerunBlocked(ctx, id)
}

// SendWorkerMessage validates the human message before the runtime owner runs
// its lifecycle gates and starts the detached intent.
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
	return s.runtime.SendWorkerMessage(ctx, id, iid, message, requestID)
}
