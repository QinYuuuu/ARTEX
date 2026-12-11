package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/require"
)

func TestChatPreflightAndConcurrentAdmission(t *testing.T) {
	m := &Manager{taskRuntime: registryForTest(map[string]*Task{"7": {ID: "7"}}, "")}
	s := &Server{m: m, engine: NewEngine(m), chatBusy: map[string]bool{"7": true}}
	_, err := s.prepareChat(t.Context(), "missing")
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.NotFound, app.Kind)
	id, err := s.prepareChat(t.Context(), "7")
	require.NoError(t, err)
	require.Equal(t, "7", id)
	_, err = s.sendChat(t.Context(), id, dto.ChatInput{Message: "hello"})
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Conflict, app.Kind)
	require.EqualError(t, err, "主 Agent 正在处理上一条消息，请稍候")
	require.True(t, s.engine.BeginDelete("7"))
	_, err = s.prepareChat(t.Context(), "7")
	require.EqualError(t, err, "任务正在删除，无法发送新消息")
	_, err = s.sendChat(t.Context(), "7", dto.ChatInput{Message: "hello"})
	require.EqualError(t, err, "任务正在删除，无法发送新消息")
}

func TestStopChatOnlyCancelsCurrentTurn(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	m := &Manager{taskRuntime: registryForTest(map[string]*Task{"7": {ID: "7"}}, "")}
	s := &Server{m: m, engine: NewEngine(m), chatBusy: map[string]bool{"7": true}, chatCancel: map[string]context.CancelCauseFunc{"7": cancel}}
	status, err := s.stopTaskChat(t.Context(), "7")
	require.NoError(t, err)
	require.Equal(t, "stopping", status)
	require.ErrorIs(t, context.Cause(ctx), agent.AbortChatStoppedByUser)
	require.True(t, s.chatBusy["7"])
	require.False(t, s.engine.IsPaused("7"))
	s.finishTaskChat("7", cancel)
	status, err = s.stopTaskChat(t.Context(), "7")
	require.NoError(t, err)
	require.Equal(t, "idle", status)
}

func TestChatUploadPathsCollisionsAndOperationRelease(t *testing.T) {
	root := t.TempDir()
	m := &Manager{dir: root, taskRuntime: registryForTest(map[string]*Task{"7": {ID: "7"}}, "")}
	s := &Server{m: m, engine: NewEngine(m)}
	source := filepath.Join(t.TempDir(), "part")
	require.NoError(t, os.WriteFile(source, []byte("hello"), 0600))
	for scope, sub := range map[string]string{"task": "tasks", "session": "sessions", "staging": "drafts"} {
		target, err := s.prepareChatUpload(t.Context(), scope, "7")
		require.NoError(t, err)
		require.Equal(t, filepath.Join(root, sub, "7", "uploads"), target.Directory)
		if scope == "task" {
			require.EqualValues(t, 1, s.engine.inflightCount("7"))
		}
		for _, want := range []string{"report.txt", "report-1.txt"} {
			out, err := s.saveChatUpload(t.Context(), target, dto.ChatUploadFile{Name: "report.txt", Size: 5, TempPath: source})
			require.NoError(t, err)
			require.Equal(t, dto.ChatAttachment{Name: want, Path: "uploads/" + want, Size: 5, Abs: filepath.Join(target.Directory, want)}, out)
			content, err := os.ReadFile(out.Abs)
			require.NoError(t, err)
			require.Equal(t, "hello", string(content))
		}
		s.finishChatUpload(t.Context(), target)
		require.Zero(t, s.engine.inflightCount("7"))
	}
}

func TestChatUploadDirectoryFailureReleasesOperation(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "tasks"), nil, 0600))
	m := &Manager{dir: root, taskRuntime: registryForTest(map[string]*Task{"7": {ID: "7"}}, "")}
	s := &Server{m: m, engine: NewEngine(m)}
	_, err := s.prepareChatUpload(t.Context(), "task", "7")
	require.ErrorContains(t, err, "建目录失败")
	require.Zero(t, s.engine.inflightCount("7"))
}
