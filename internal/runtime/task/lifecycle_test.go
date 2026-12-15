package task

import (
	"context"
	"errors"
	"testing"
	"time"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

type lifecycleAdmission struct {
	admit  func(Handle, string) (bool, error)
	resume func(Handle) (bool, error)
	begin  func(string) bool
	abort  func(string)
}

func (a lifecycleAdmission) Admit(t Handle, mode string) (bool, error) { return a.admit(t, mode) }
func (a lifecycleAdmission) ResumePaused(t Handle) (bool, error)       { return a.resume(t) }
func (a lifecycleAdmission) BeginDelete(id string) bool                { return a.begin(id) }
func (a lifecycleAdmission) AbortDelete(id string)                     { a.abort(id) }

type lifecycleRunner struct {
	begin    func(string) (func(), bool)
	run      func(context.Context, Handle)
	stop     func(string)
	deadline func(context.Context, Handle)
}

func (r lifecycleRunner) BeginOperation(id string) (func(), bool)     { return r.begin(id) }
func (r lifecycleRunner) Run(ctx context.Context, h Handle)           { r.run(ctx, h) }
func (r lifecycleRunner) StopTask(id string)                          { r.stop(id) }
func (r lifecycleRunner) StartDeadline(ctx context.Context, h Handle) { r.deadline(ctx, h) }

func TestCreationPublishesOnlyAfterCommit(t *testing.T) {
	r := &taskRegistry{}
	r.Write(func(w Writer) { w.Put(fixtureHandle("1")); w.SetActive("1") })
	in := dto.TaskCreate{Description: "description", Goal: "goal", CompanyIDs: []int64{8}}
	failure := errors.New("insert failed")
	insertErr := failure
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().CreateTaskWithOptions(in.Description, in.Goal, db.TaskCreateOptions{CompanyIDs: in.CompanyIDs}).RunAndReturn(func(string, string, db.TaskCreateOptions) (*db.Task, error) {
		require.False(t, r.state().companyMu.TryLock())
		require.Equal(t, "1", r.ActiveID())
		require.False(t, r.Exists("7"))
		return &db.Task{ID: 7, Description: in.Description, Goal: in.Goal}, insertErr
	}).Twice()
	r.execution = &execution{Tasks: store}
	_, err := r.CreateTask(in, "1")
	require.ErrorIs(t, err, failure)
	require.False(t, r.Exists("7"))
	require.True(t, r.state().companyMu.TryLock())
	r.state().companyMu.Unlock()
	insertErr = nil
	created, err := r.CreateTask(in, "1")
	require.NoError(t, err)
	require.Equal(t, "7", r.ActiveID())
	require.True(t, r.Exists("7"))
	require.Equal(t, "7", created.Info().ID)
	require.Equal(t, "1", created.Info().ParentRef)
	require.Equal(t, in.Description, created.Info().Description)
	require.True(t, r.state().companyMu.TryLock())
	r.state().companyMu.Unlock()
}

func TestCreatedTaskStaysBoundToOriginalInstance(t *testing.T) {
	var original Handle
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().CreateTaskWithOptions("", "", db.TaskCreateOptions{}).Return(&db.Task{ID: 7, ExplorationID: 70}, nil).Once()
	restored := NewHandle(dto.TaskInfo{ID: "7", ExplorationID: 71}, LifecycleSnapshot{}, LLMState{}, nil)
	r := &taskRegistry{}
	deleting := true
	releases := 0
	r.execution = &execution{
		Tasks: store,
		Engine: &controlEngine{lifecycleRunner: lifecycleRunner{begin: func(id string) (func(), bool) {
			require.Equal(t, "7", id)
			if deleting {
				return nil, false
			}
			return func() { releases++ }, true
		}}},
		Admission: lifecycleAdmission{admit: func(task Handle, mode string) (bool, error) {
			require.Same(t, original, task)
			require.Equal(t, "bootstrap", mode)
			return false, errors.New("stale task")
		}},
	}
	created, err := r.CreateTask(dto.TaskCreate{}, "")
	require.NoError(t, err)
	original = r.Resolve("7")
	_, ok := created.BeginOperation()
	require.False(t, ok)
	deleting = false
	release, ok := created.BeginOperation()
	require.True(t, ok)
	release()
	r.Write(func(w Writer) { w.Put(restored) })
	_, ok = created.BeginOperation()
	require.False(t, ok)
	require.Equal(t, 2, releases)
	require.EqualValues(t, 70, created.Snapshot().Info.ExplorationID)
	_, err = created.Admit("bootstrap")
	require.EqualError(t, err, "stale task")
}

func TestDeleteLifecycle(t *testing.T) {
	failure := errors.New("storage failed")
	warning := &apperrors.TaskDeleteCommittedError{Cause: errors.New("purge failed")}
	for _, tc := range []struct {
		name       string
		storeErr   error
		wantErr    error
		wantEvents string
	}{
		{"duplicate", nil, apperrors.New(apperrors.Conflict, "任务正在删除"), "begin"},
		{"busy", nil, apperrors.New(apperrors.Conflict, "任务仍有运行中的 Agent，删除已取消"), "begin cancel wait abort"},
		{"side", nil, apperrors.New(apperrors.Conflict, "side failed"), "begin cancel wait side abort"},
		{"rollback", failure, failure, "begin cancel wait side delete abort"},
		{"success", nil, nil, "begin cancel wait side delete stop evict"},
		{"cleanup warning", warning, nil, "begin cancel wait side delete stop evict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &taskRegistry{}
			r.Write(func(w Writer) { w.Put(fixtureHandle("7")); w.Put(fixtureHandle("8")); w.SetActive("7") })
			events := ""
			record := func(event, id string) {
				require.Equal(t, "7", id)
				if events != "" {
					events += " "
				}
				events += event
			}

			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			opts := dto.TaskDeleteOptions{DeleteFiles: true}
			deletion := mockcomponent.NewMockTaskDeletion(t)
			if tc.name != "duplicate" && tc.name != "busy" && tc.name != "side" {
				deletion.EXPECT().Delete("7", opts).Run(func(id string, got dto.TaskDeleteOptions) {
					record("delete", id)
					require.True(t, r.Exists(id))
				}).Return(dto.TaskDeleteResult{Deleted: "7", FilesDeleted: true, AssetsDetached: 2}, tc.storeErr).Once()
			}
			r.execution = &execution{
				Admission: lifecycleAdmission{
					begin: func(id string) bool { record("begin", id); return tc.name != "duplicate" },
					abort: func(id string) { record("abort", id) },
				},
				Drain: drain{
					Runs: newRuns(),
					Chat: drainChat{
						cancel: func(id string, cause error) {
							require.ErrorIs(t, cause, apperrors.AbortTaskDeleted)
							record("cancel", id)
						},
						busy: func(id string) bool {
							record("wait", id)
							if tc.name == "busy" {
								cancel()
								return true
							}
							return false
						},
					},
					SideQuestions: func(c context.Context, id string) error {
						record("side", id)
						deadline, _ := ctx.Deadline()
						got, _ := c.Deadline()
						require.Equal(t, deadline, got)
						if tc.name == "side" {
							return errors.New("side failed")
						}
						return nil
					},
				},
				Deletion: deletion,
				Engine: &controlEngine{lifecycleRunner: lifecycleRunner{stop: func(id string) {
					record("stop", id)
					require.False(t, r.Exists(id))
					require.Equal(t, "8", r.ActiveID())
				}}},
				EvictAgents: func(id string) { record("evict", id) },
			}
			out, err := r.DeleteTask(ctx, "7", opts)
			require.Equal(t, tc.wantErr, err)
			require.Equal(t, tc.wantEvents, events)
			if tc.wantErr != nil {
				require.Zero(t, out)
				require.Equal(t, "7", r.ActiveID())
				return
			}
			want := dto.TaskDeleteResult{Deleted: "7", FilesDeleted: true, AssetsDetached: 2}
			if tc.storeErr != nil {
				want.CleanupWarning = warning.Error()
			}
			require.Equal(t, want, out)
		})
	}
}
