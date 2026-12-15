package server

import (
	"context"
	"path/filepath"
	"strconv"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/chatruntime"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// chatExecution supplies live application effects to the chat component. It
// borrows the runtime resources and delegates task revival to the coordinator;
// it owns no state.
type chatExecution struct {
	tasks *TaskCoordinator
}

func (s *Server) chatExecution() chatruntime.Execution {
	return chatExecution{tasks: s.TaskCoordinator}
}

func (e chatExecution) BeginTurn() (context.Context, func(), bool) {
	return e.tasks.life.users.Begin(e.tasks.ctx)
}

func (e chatExecution) MainSegment(taskID string) int {
	t, ok := e.tasks.taskRegistry().LookupExact(taskID)
	if !ok {
		return 0
	}
	seg, _ := db.NewMainSessionStoreWithDB(e.tasks.pg).CurrentMainSeg(t.Info().ExplorationID)
	return seg
}

func (e chatExecution) EmitActivity(taskID string, activity chatruntime.Activity) {
	t, ok := e.tasks.taskRegistry().LookupExact(taskID)
	if !ok {
		return
	}
	seg := activity.MainSeg
	e.tasks.engine.events.Emit(t.Info(), dto.ActivityEvent{
		Worker:  activity.Worker,
		Kind:    activity.Kind,
		Summary: activity.Summary,
		Detail:  activity.Detail,
		IsError: activity.IsError,
		MainSeg: &seg,
	})
}

func (e chatExecution) MainAgent(taskID string) (chatruntime.Sender, bool) {
	t, ok := e.tasks.taskRegistry().LookupExact(taskID)
	if !ok || !e.tasks.agents.TaskAvailable(t.TaskLLMState(), "mainagent") {
		return nil, false
	}
	return chatMainAgent{tasks: e.tasks, task: t, main: e.tasks.agents.AgentsForTask(t.TaskID()).Main}, true
}

// chatMainAgent runs one detached main-agent turn on the live task handle.
type chatMainAgent struct {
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
	taskDir := filepath.Join(r.tasks.dir, "tasks", info.ID)
	agentMsg := agent.MessageWithAttachments(message, attachments, taskDir)
	r.tasks.engine.BeginLLMCall(info.ID)
	defer r.tasks.engine.EndLLMCall(info.ID)
	_, err := r.main.Chat(ctx, maTaskID, seg, agent.NewBlackboard(info.ExplorationID), info.Goal, agentMsg,
		func(rec db.Activity) {
			rec.MainSeg = &seg
			r.tasks.engine.events.Emit(info, dto.ActivityEvent(rec))
		},
		t.Notify, resume, t.NotifyGoal, t.NotifyHint)
	return err
}
