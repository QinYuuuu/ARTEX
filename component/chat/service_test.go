package chat

import (
	"errors"
	"path/filepath"
	"testing"

	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

type taskObservation struct {
	taskruntime.Observation
	id string
}

func (o taskObservation) TaskID() string { return o.id }

func TestPrepareTaskSelectionAndDeletion(t *testing.T) {
	for _, tt := range []struct {
		name, key, id string
		deleting      bool
		message       string
	}{
		{name: "explicit task", key: "8", id: "8"},
		{name: "default active task", id: "7"},
		{name: "active alias", key: "active", id: "7"},
		{name: "missing explicit task", key: "missing", message: "no active task"},
		{name: "no active task", key: "active", message: "no active task"},
		{name: "deleting selected task", key: "active", id: "7", deleting: true, message: "任务正在删除，无法发送新消息"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tasks := mockruntime.NewMockTaskRegistry(t)
			if tt.id == "" {
				tasks.EXPECT().ResolveTask(tt.key).Return(nil, false).Once()
			} else {
				tasks.EXPECT().ResolveTask(tt.key).Return(taskObservation{id: tt.id}, true).Once()
				tasks.EXPECT().IsDeleting(tt.id).Return(tt.deleting).Once()
			}
			id, err := (&service{registry: tasks}).Prepare(t.Context(), tt.key)
			if tt.message == "" {
				require.NoError(t, err)
				require.Equal(t, tt.id, id)
				return
			}
			require.Empty(t, id)
			require.EqualError(t, err, tt.message)
			var app *apperrors.Error
			require.ErrorAs(t, err, &app)
			if tt.deleting {
				require.Equal(t, apperrors.Conflict, app.Kind)
			} else {
				require.Equal(t, apperrors.NotFound, app.Kind)
			}
		})
	}
}

type uploadStoreFunc func(string, string, string) (string, error)

func (f uploadStoreFunc) Mkdir(string) error { panic("unexpected mkdir") }

func (f uploadStoreFunc) SaveUpload(directory, name, source string) (string, error) {
	return f(directory, name, source)
}

func TestSaveUploadResultAndError(t *testing.T) {
	diskErr := errors.New("disk full")
	for _, failure := range []error{nil, diskErr} {
		t.Run(map[bool]string{true: "failure", false: "success"}[failure != nil], func(t *testing.T) {
			target := dto.ChatUploadTarget{Directory: filepath.Join("workspace", "uploads"), TaskKey: "7"}
			file := dto.ChatUploadFile{Name: "report.txt", TempPath: "request-part", Size: 123}
			dest := filepath.Join(target.Directory, "report-1.txt")
			s := &service{files: uploadStoreFunc(func(directory, name, source string) (string, error) {
				require.Equal(t, target.Directory, directory)
				require.Equal(t, file.Name, name)
				require.Equal(t, file.TempPath, source)
				return dest, failure
			})}
			out, err := s.SaveUpload(t.Context(), target, file)
			if failure != nil {
				require.ErrorIs(t, err, diskErr)
				require.Equal(t, dto.ChatAttachment{}, out)
				return
			}
			require.NoError(t, err)
			require.Equal(t, dto.ChatAttachment{Name: "report-1.txt", Path: "uploads/report-1.txt", Size: 123, Abs: dest}, out)
		})
	}
}
