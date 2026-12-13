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

// chatExecution supplies live application effects to the chat component while
// the runtime owner keeps task handles, agents and engine state.
type chatExecution struct{ s *Server }

func (s *Server) chatExecution() chatruntime.Execution { return chatExecution{s: s} }

func (e chatExecution) BeginTurn() (context.Context, func(), bool) {
	return e.s.life.users.Begin(e.s.ctx)
}

func (e chatExecution) MainSegment(taskID string) int {
	t, ok := lookupTask(e.s.taskRegistry(), taskID)
	if !ok {
		return 0
	}
	seg, _ := t.Store.CurrentMainSeg()
	return seg
}

func (e chatExecution) EmitActivity(taskID string, activity chatruntime.Activity) {
	t, ok := lookupTask(e.s.taskRegistry(), taskID)
	if !ok {
		return
	}
	seg := activity.MainSeg
	e.s.engine.emitActivity(t, db.Activity{
		Worker:  activity.Worker,
		Kind:    activity.Kind,
		Summary: activity.Summary,
		Detail:  activity.Detail,
		IsError: activity.IsError,
		MainSeg: &seg,
	})
}

func (e chatExecution) MainAgent(taskID string) (chatruntime.Sender, bool) {
	t, ok := lookupTask(e.s.taskRegistry(), taskID)
	if !ok || !e.s.agents.TaskAvailable(t.TaskLLMState(), "mainagent") {
		return nil, false
	}
	return chatMainAgent{s: e.s, task: t, main: e.s.agents.AgentsForTask(t.ID).Main}, true
}

func (e chatExecution) Fallback(taskID, message string) (string, error) {
	t, ok := lookupTask(e.s.taskRegistry(), taskID)
	if !ok {
		return "", apperrors.New(apperrors.Conflict, "任务正在删除，无法发送新消息")
	}
	return e.s.fallbackChat(t, message), nil
}

// chatMainAgent runs one detached main-agent turn on the live task handle.
type chatMainAgent struct {
	s    *Server
	task *Task
	main *agent.MainAgent
}

func (r chatMainAgent) Run(ctx context.Context, seg int, message string, attachments []dto.ChatAttachment) error {
	t := r.task
	maTaskID, _ := strconv.ParseInt(t.ID, 10, 64)
	resume := func() { r.s.reviveTask(t) } // set_goals 新增目标 → 把任务拉回 running
	// taskDir = agent 的工作目录(CWD),与 chatUpload 落盘、ensureRunDir 一致。
	taskDir := filepath.Join(r.s.dir, "tasks", t.ID)
	agentMsg := composeAgentMessage(message, attachments, taskDir)
	r.s.engine.BeginLLMCall(t.ID)
	defer r.s.engine.EndLLMCall(t.ID)
	_, err := r.main.Chat(ctx, maTaskID, seg, r.s.assets, t.Store, t.Goal, agentMsg,
		func(rec db.Activity) {
			rec.MainSeg = &seg
			r.s.engine.emitActivity(t, rec)
		},
		t.Notify, resume, t.NotifyGoal, t.NotifyHint)
	return err
}
