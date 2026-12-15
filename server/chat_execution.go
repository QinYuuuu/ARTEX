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
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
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
	t, ok := e.r.taskRegistry().LookupExact(taskID)
	if !ok {
		return 0
	}
	seg, _ := db.NewMainSessionStoreWithDB(e.r.pg).CurrentMainSeg(t.Info().ExplorationID)
	return seg
}

func (e chatExecution) EmitActivity(taskID string, activity chatruntime.Activity) {
	t, ok := e.r.taskRegistry().LookupExact(taskID)
	if !ok {
		return
	}
	seg := activity.MainSeg
	e.r.engine.emitActivity(t.Info(), db.Activity{
		Worker:  activity.Worker,
		Kind:    activity.Kind,
		Summary: activity.Summary,
		Detail:  activity.Detail,
		IsError: activity.IsError,
		MainSeg: &seg,
	})
}

func (e chatExecution) MainAgent(taskID string) (chatruntime.Sender, bool) {
	t, ok := e.r.taskRegistry().LookupExact(taskID)
	if !ok || !e.r.agents.TaskAvailable(t.TaskLLMState(), "mainagent") {
		return nil, false
	}
	return chatMainAgent{r: e.r, tasks: e.tasks, task: t, main: e.r.agents.AgentsForTask(t.TaskID()).Main}, true
}

func (e chatExecution) Fallback(taskID, message string) (string, error) {
	t, ok := e.r.taskRegistry().LookupExact(taskID)
	if !ok {
		return "", apperrors.New(apperrors.Conflict, "任务正在删除，无法发送新消息")
	}
	return e.tasks.fallbackChat(t.Info(), message), nil
}

// chatMainAgent runs one detached main-agent turn on the live task handle.
type chatMainAgent struct {
	r     *Runtime
	tasks *TaskCoordinator
	task  taskruntime.Handle
	main  *agent.MainAgent
}

func (r chatMainAgent) Run(ctx context.Context, seg int, message string, attachments []dto.ChatAttachment) error {
	t := r.task
	info := t.Info()
	maTaskID, _ := strconv.ParseInt(info.ID, 10, 64)
	resume := func() { r.tasks.reviveTask(t) } // set_goals 新增目标 → 把任务拉回 running
	// taskDir = agent 的工作目录(CWD),与 chatUpload 落盘、ensureRunDir 一致。
	taskDir := filepath.Join(r.r.dir, "tasks", info.ID)
	agentMsg := agent.MessageWithAttachments(message, attachments, taskDir)
	r.r.engine.BeginLLMCall(info.ID)
	defer r.r.engine.EndLLMCall(info.ID)
	_, err := r.main.Chat(ctx, maTaskID, seg, r.r.engine.assets, agent.NewBlackboard(info.ExplorationID), info.Goal, agentMsg,
		func(rec db.Activity) {
			rec.MainSeg = &seg
			r.r.engine.emitActivity(info, rec)
		},
		t.Notify, resume, t.NotifyGoal, t.NotifyHint)
	return err
}
