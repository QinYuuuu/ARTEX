package chat

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	chatfile "github.com/Autumn-27/artex/builder/file/chat"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	chatruntime "github.com/Autumn-27/artex/internal/runtime/chat"
	"github.com/stretchr/testify/require"
)

func TestStatusAndStopShareTurnState(t *testing.T) {
	for _, key := range []string{"", "active", "7"} {
		t.Run("key="+key, func(t *testing.T) {
			registry := mockruntime.NewMockTaskRegistry(t)
			registry.EXPECT().ResolveTask(key).Return(taskObservation{id: "7"}, true)
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			state := &chatruntime.State{}
			require.NoError(t, state.WithLock(func(v *chatruntime.Locked) error { v.Start("7", cancel); return nil }))
			s := &service{registry: registry, state: state}
			running, err := s.Status(t.Context(), key)
			require.NoError(t, err)
			require.True(t, running)
			status, err := s.Stop(t.Context(), key)
			require.NoError(t, err)
			require.Equal(t, "stopping", status)
			require.ErrorIs(t, context.Cause(ctx), apperrors.AbortChatStoppedByUser)
			running, err = s.Status(t.Context(), key)
			require.NoError(t, err)
			require.True(t, running, "cancellation is not completion")
			state.Finish("7", cancel, context.Canceled)
			status, err = s.Stop(t.Context(), key)
			require.NoError(t, err)
			require.Equal(t, "idle", status)
		})
	}
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().ResolveTask("missing").Return(nil, false).Twice()
	s := &service{registry: registry}
	_, err := s.Status(t.Context(), "missing")
	require.EqualError(t, err, "task not found")
	_, err = s.Stop(t.Context(), "missing")
	require.EqualError(t, err, "task not found")
}

type directoryStore struct {
	chatfile.Store
	mkdir func(string) error
}

func (s directoryStore) Mkdir(path string) error { return s.mkdir(path) }

func TestPrepareUploadValidationBeforeFilesystemAndAdmission(t *testing.T) {
	for _, tt := range []struct{ scope, id, message string }{
		{"invalid", "../x", "scope 必须是 task / session / staging"},
		{"task", "", "非法 id"},
		{"session", "../x", "非法 id"},
		{"staging", "x/y", "非法 id"},
	} {
		_, err := (&service{}).PrepareUpload(t.Context(), tt.scope, tt.id)
		require.EqualError(t, err, tt.message)
	}
	for _, exists := range []bool{false, true} {
		t.Run(map[bool]string{false: "missing", true: "deleting"}[exists], func(t *testing.T) {
			registry := mockruntime.NewMockTaskRegistry(t)
			engine := mockruntime.NewMockEngine(t)

			registry.EXPECT().ResolveTask("7").Return(taskObservation{id: "7"}, exists).Once()
			if exists {
				engine.EXPECT().BeginOperation("7").Return(nil, false).Once()
			}
			s := &service{registry: registry, engine: engine}
			target, err := s.PrepareUpload(t.Context(), "task", "7")
			require.Equal(t, dto.ChatUploadTarget{}, target)
			var app *apperrors.Error
			require.ErrorAs(t, err, &app)
			if exists {
				require.Equal(t, apperrors.Conflict, app.Kind)
			} else {
				require.Equal(t, apperrors.NotFound, app.Kind)
			}
		})
	}
}

func TestUploadOperationReleaseAndDirectoryFailure(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "directory failure"}[fail], func(t *testing.T) {
			registry := mockruntime.NewMockTaskRegistry(t)
			engine := mockruntime.NewMockEngine(t)

			registry.EXPECT().ResolveTask("7").Return(taskObservation{id: "7"}, true).Once()
			released := 0
			engine.EXPECT().BeginOperation("7").Return(func() { released++ }, true).Once()
			dirErr := errors.New("read only filesystem")
			state := &chatruntime.State{}
			s := &service{registry: registry, engine: engine, state: state, workDir: "root", files: directoryStore{mkdir: func(path string) error {
				require.Equal(t, filepath.Join("root", "tasks", "7", "uploads"), path)
				require.Zero(t, released)
				if fail {
					return dirErr
				}
				return nil
			}}}
			target, err := s.PrepareUpload(t.Context(), "task", "7")
			if fail {
				require.ErrorIs(t, err, dirErr)
				require.ErrorContains(t, err, "建目录失败")
				require.Equal(t, dto.ChatUploadTarget{}, target)
			} else {
				require.NoError(t, err)
				require.Equal(t, "7", target.TaskKey)
				require.NotEmpty(t, target.OperationID)
				require.Zero(t, released)
				// A different component instance releases through the same state.
				other := &service{state: state}
				other.FinishUpload(t.Context(), target)
				other.FinishUpload(t.Context(), target)
			}
			require.Equal(t, 1, released)
		})
	}
}

func TestSessionAndStagingUploadsNeedNoTaskOperation(t *testing.T) {
	for scope, sub := range map[string]string{"session": "sessions", "staging": "drafts"} {
		s := &service{workDir: "root", state: &chatruntime.State{}, files: directoryStore{mkdir: func(path string) error {
			require.Equal(t, filepath.Join("root", sub, "new-draft_1", "uploads"), path)
			return nil
		}}}
		target, err := s.PrepareUpload(t.Context(), scope, "new-draft_1")
		require.NoError(t, err)
		require.Empty(t, target.TaskKey)
		require.Empty(t, target.OperationID)
		s.FinishUpload(t.Context(), target)
	}
}
