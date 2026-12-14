package server

import (
	"context"
	"path/filepath"
	"strconv"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/chatruntime"
)

// chatExecution supplies live application effects to the chat component. It
// borrows the runtime resources and delegates task revival to the coordinator;
// it owns no state.
type chatExecution struct {
	r     *Runtime
	tasks *TaskCoordinator
}

func (s *Server) chatExecution() chatruntime.Execution {
	return chatExecution{r: s.Runtime, tasks: s.TaskCoordinator}
}

func (e chatExecution) BeginTurn() (context.Context, func(), bool) {
	return e.r.life.users.Begin(e.r.ctx)
}

func (e chatExecution) MainSegment(taskID string) int {
	t, ok := lookupTask(e.r.taskRegistry(), taskID)
	if !ok {
		return 0
	}
	seg, _ := t.Store.CurrentMainSeg()
	return seg
}

func (e chatExecution) EmitActivity(taskID string, activity chatruntime.Activity) {
	t, ok := lookupTask(e.r.taskRegistry(), taskID)
	if !ok {
		return
	}
	seg := activity.MainSeg
	e.r.engine.emitActivity(t, db.Activity{
		Worker:  activity.Worker,
		Kind:    activity.Kind,
		Summary: activity.Summary,
		Detail:  activity.Detail,
		IsError: activity.IsError,
		MainSeg: &seg,
	})
}

func (e chatExecution) MainAgent(taskID string) (chatruntime.Sender, bool) {
	t, ok := lookupTask(e.r.taskRegistry(), taskID)
	if !ok || !e.r.agents.TaskAvailable(t.TaskLLMState(), "mainagent") {
		return nil, false
	}
	return chatMainAgent{r: e.r, tasks: e.tasks, task: t, main: e.r.agents.AgentsForTask(t.ID).Main}, true
}

func (e chatExecution) Fallback(taskID, message string) (string, error) {
	t, ok := lookupTask(e.r.taskRegistry(), taskID)
	if !ok {
		return "", apperrors.New(apperrors.Conflict, "任务正在删除，无法发送新消息")
	}
	return e.tasks.fallbackChat(t, message), nil
}

// chatMainAgent runs one detached main-agent turn on the live task handle.
type chatMainAgent struct {
	r     *Runtime
	tasks *TaskCoordinator
	task  *Task
	main  *agent.MainAgent
}

func (r chatMainAgent) Run(ctx context.Context, seg int, message string, attachments []dto.ChatAttachment) error {
	t := r.task
	maTaskID, _ := strconv.ParseInt(t.ID, 10, 64)
	resume := func() { r.tasks.reviveTask(t) } // set_goals 新增目标 → 把任务拉回 running
	// taskDir = agent 的工作目录(CWD),与 chatUpload 落盘、ensureRunDir 一致。
	taskDir := filepath.Join(r.r.dir, "tasks", t.ID)
	agentMsg := agent.MessageWithAttachments(message, attachments, taskDir)
	r.r.engine.BeginLLMCall(t.ID)
	defer r.r.engine.EndLLMCall(t.ID)
	_, err := r.main.Chat(ctx, maTaskID, seg, r.r.assets, t.Store, t.Goal, agentMsg,
		func(rec db.Activity) {
			rec.MainSeg = &seg
			r.r.engine.emitActivity(t, rec)
		},
		t.Notify, resume, t.NotifyGoal, t.state.NotifyHint)
	return err
}
