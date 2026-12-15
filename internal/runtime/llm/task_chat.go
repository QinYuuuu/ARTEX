package llm

import (
	"context"
	"path/filepath"
	"strconv"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	chatruntime "github.com/Autumn-27/artex/internal/runtime/chat"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// TaskChatExecution borrows the task agent slot populated during model binding.
type TaskChatExecution struct {
	Context   context.Context
	Models    *TaskExecution
	Admission taskruntime.Admission
	Sessions  db.MainSessionStore
}

var _ chatruntime.Execution = TaskChatExecution{}

func (e TaskChatExecution) BeginTurn() (context.Context, func(), bool) {
	return e.Models.Runs.Users.Begin(e.Context)
}

func (e TaskChatExecution) MainSegment(taskID string) int {
	t, ok := e.Models.Runs.Registry.LookupExact(taskID)
	if !ok {
		return 0
	}
	seg, _ := e.Sessions.CurrentMainSeg(t.Info().ExplorationID)
	return seg
}

func (e TaskChatExecution) EmitActivity(taskID string, activity chatruntime.Activity) {
	t, ok := e.Models.Runs.Registry.LookupExact(taskID)
	if !ok {
		return
	}
	seg := activity.MainSeg
	e.Models.Events.Emit(t.Info(), dto.ActivityEvent{
		Worker:  activity.Worker,
		Kind:    activity.Kind,
		Summary: activity.Summary,
		Detail:  activity.Detail,
		IsError: activity.IsError,
		MainSeg: &seg,
	})
}

func (e TaskChatExecution) MainAgent(taskID string) (chatruntime.Sender, bool) {
	t, ok := e.Models.Runs.Registry.LookupExact(taskID)
	if !ok || !e.Models.TaskAvailable(t.TaskLLMState(), "mainagent") {
		return nil, false
	}
	return chatMainAgent{models: e.Models, admission: e.Admission, task: t, main: e.Models.AgentsForTask(t.TaskID()).Main}, true
}

type taskChatAgent interface {
	Chat(context.Context, int64, int, *agent.Blackboard, string, string, func(db.Activity), func(), func(), func([]string), func([]string)) (string, error)
}

// chatMainAgent runs one detached main-agent turn on the live task handle.
type chatMainAgent struct {
	models    *TaskExecution
	admission taskruntime.Admission
	task      taskruntime.Handle
	main      taskChatAgent
}

func (r chatMainAgent) Run(ctx context.Context, seg int, message string, attachments []dto.ChatAttachment) error {
	t := r.task
	info := t.Info()
	maTaskID, _ := strconv.ParseInt(info.ID, 10, 64)
	resume := func() { taskruntime.Revive(r.admission, t) } // set_goals 新增目标 → 把任务拉回 running
	// taskDir = agent 的工作目录(CWD),与 chatUpload 落盘、ensureRunDir 一致。
	taskDir := filepath.Join(r.models.Dir, "tasks", info.ID)
	agentMsg := agent.MessageWithAttachments(message, attachments, taskDir)
	r.models.Runs.BeginLLMCall(info.ID)
	defer r.models.Runs.EndLLMCall(info.ID)
	_, err := r.main.Chat(ctx, maTaskID, seg, agent.NewBlackboard(info.ExplorationID), info.Goal, agentMsg,
		func(rec db.Activity) {
			rec.MainSeg = &seg
			r.models.Events.Emit(info, dto.ActivityEvent(rec))
		},
		t.Notify, resume, t.NotifyGoal, t.NotifyHint)
	return err
}
