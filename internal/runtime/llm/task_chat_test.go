package llm

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/lifecycle"
	chatruntime "github.com/Autumn-27/artex/internal/runtime/chat"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

type chatAdmission struct {
	taskruntime.Admission
	admitted taskruntime.Handle
	mode     string
}

func (a *chatAdmission) Admit(h taskruntime.Handle, mode string) (bool, error) {
	a.admitted, a.mode = h, mode
	return false, nil
}

type chatResponder struct {
	message string
	id      int64
	seg     int
	onCall  func()
}

func (r *chatResponder) Chat(_ context.Context, id int64, seg int, _ *agent.Blackboard, _, message string, emit func(db.Activity), notify, resume func(), goal, hint func([]string)) (string, error) {
	r.message, r.id, r.seg = message, id, seg
	r.onCall()
	emit(db.Activity{Worker: "main", Kind: "text", Summary: "reply"})
	goal([]string{"added"})
	hint([]string{"hint"})
	notify()
	resume()
	return "", errors.New("turn ended")
}

func TestTaskChatRetainsHandleSegmentAndOperationLifetime(t *testing.T) {
	models, env, _ := agentFixture(t)
	var users lifecycle.Group
	engine := env.engine.EXPECT()
	engine.BeginTurn(t.Context()).RunAndReturn(users.Begin).Twice()
	writer := mockcomponent.NewMockActivityWriter(t)
	models.Events = &explorationruntime.Publisher{Writer: writer}
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	task := taskruntime.NewHandle(info, taskruntime.LifecycleSnapshot{}, taskruntime.LLMState{}, nil)
	engine.LookupExact("active").Return(nil, false).Once()
	current := task
	engine.LookupExact("7").RunAndReturn(func(string) (taskruntime.Handle, bool) { return current, true })
	sessions := mockdb.NewMockMainSessionStore(t)
	admission := &chatAdmission{}
	chat := TaskChatExecution{Context: t.Context(), Models: &models, Admission: admission, Sessions: sessions}
	require.Zero(t, chat.MainSegment("active"))
	_, ok := chat.MainAgent("7")
	require.False(t, ok)
	sessions.EXPECT().CurrentMainSeg(int64(70)).Return(3, nil).Once()
	seg := chat.MainSegment("7")
	require.Equal(t, 3, seg)
	writer.EXPECT().Append(info, dto.ActivityEvent{Worker: "user", Kind: "text", Summary: "question", MainSeg: &seg}).Return(1, nil).Once()
	chat.EmitActivity("7", chatruntime.Activity{Worker: "user", Kind: "text", Summary: "question", MainSeg: seg})
	task.SetTaskLLMState(taskruntime.LLMState{ProfileIDs: []int64{1}, ActiveID: new(int64(1))})
	sender, ok := chat.MainAgent("7")
	require.True(t, ok)
	turn := sender.(chatMainAgent)
	require.Same(t, models.AgentsForTask("7").Main, turn.main)
	replacement := taskruntime.NewHandle(dto.TaskInfo{ID: "7", ExplorationID: 71}, taskruntime.LifecycleSnapshot{}, taskruntime.LLMState{}, nil)
	current = replacement
	active := false
	engine.BeginLLMCall("7").Run(func(string) { active = true }).Once()
	engine.EndLLMCall("7").Run(func(string) { active = false }).Once()
	responder := &chatResponder{onCall: func() { require.True(t, active) }}
	turn.main = responder
	writer.EXPECT().Append(info, dto.ActivityEvent{Worker: "main", Kind: "text", Summary: "reply", MainSeg: &seg}).Return(2, nil).Once()
	ctx, finish, ok := chat.BeginTurn()
	require.True(t, ok)
	defer finish()
	err := turn.Run(ctx, seg, "question", []dto.ChatAttachment{{Path: "uploads/a.txt", Size: 1}})
	require.EqualError(t, err, "turn ended")
	require.False(t, active)
	require.EqualValues(t, 7, responder.id)
	require.Equal(t, seg, responder.seg)
	require.Contains(t, responder.message, filepath.Join(models.Dir, "tasks", "7", "uploads/a.txt"))
	require.Same(t, task, admission.admitted)
	require.Equal(t, "resume", admission.mode)
	require.Len(t, task.DrainTriggers(), 2)
	require.Empty(t, replacement.Wakeups())
	finish()
	users.Wait()
	_, _, ok = chat.BeginTurn()
	require.False(t, ok)
}
