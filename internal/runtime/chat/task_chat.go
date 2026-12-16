package chat

import (
	"context"
	"path/filepath"
	"strconv"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// TaskChatExecution runs chat turns on the application scheduler.
type TaskChatExecution struct {
	Context   context.Context
	Dir       string
	Events    *explorationruntime.Publisher
	Scheduler taskruntime.Scheduler
	Sessions  db.MainSessionStore
}

var _ Execution = TaskChatExecution{}

func (e TaskChatExecution) BeginTurn() (context.Context, func(), bool) {
	return e.Scheduler.Engine().BeginTurn(e.Context)
}

func (e TaskChatExecution) MainSegment(taskID string) int {
	t, ok := e.Scheduler.Engine().LookupExact(taskID)
	if !ok {
		return 0
	}
	seg, _ := e.Sessions.CurrentMainSeg(t.Info().ExplorationID)
	return seg
}

func (e TaskChatExecution) EmitActivity(taskID string, activity Activity) {
	t, ok := e.Scheduler.Engine().LookupExact(taskID)
	if !ok {
		return
	}
	seg := activity.MainSeg
	e.Events.Emit(t.Info(), dto.ActivityEvent{
		Worker:  activity.Worker,
		Kind:    activity.Kind,
		Summary: activity.Summary,
		Detail:  activity.Detail,
		IsError: activity.IsError,
		MainSeg: &seg,
	})
}

func (e TaskChatExecution) MainAgent(taskID string) (Sender, bool) {
	engine := e.Scheduler.Engine()
	t, ok := engine.LookupExact(taskID)
	if !ok {
		return nil, false
	}
	main := engine.MainAgent(t)
	if main == nil {
		return nil, false
	}
	return chatMainAgent{execution: e, task: t, main: main}, true
}

type taskChatAgent interface {
	Chat(context.Context, int64, int, *agent.Blackboard, string, string, func(db.Activity), func(), func(), func([]string), func([]string)) (string, error)
}

// chatMainAgent runs one detached main-agent turn on the live task handle.
type chatMainAgent struct {
	execution TaskChatExecution
	task      taskruntime.Handle
	main      taskChatAgent
}

func (r chatMainAgent) Run(ctx context.Context, seg int, message string, attachments []dto.ChatAttachment) error {
	t := r.task
	info := t.Info()
	maTaskID, _ := strconv.ParseInt(info.ID, 10, 64)
	resume := func() { taskruntime.Revive(r.execution.Scheduler, t) } // set_goals 新增目标 → 把任务拉回 running
	// taskDir = agent 的工作目录(CWD),与 chatUpload 落盘、ensureRunDir 一致。
	taskDir := filepath.Join(r.execution.Dir, "tasks", info.ID)
	agentMsg := agent.MessageWithAttachments(message, attachments, taskDir)
	engine := r.execution.Scheduler.Engine()
	engine.BeginLLMCall(info.ID)
	defer engine.EndLLMCall(info.ID)
	_, err := r.main.Chat(ctx, maTaskID, seg, agent.NewBlackboard(info.ExplorationID), info.Goal, agentMsg,
		func(rec db.Activity) {
			rec.MainSeg = &seg
			r.execution.Events.Emit(info, dto.ActivityEvent(rec))
		},
		t.Notify, resume, t.NotifyGoal, t.NotifyHint)
	return err
}
