package task

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/require"
)

type lifecycleStore struct {
	insert func(dto.TaskCreate, string) (Handle, error)
	remove func(string, dto.TaskDeleteOptions) (dto.TaskDeleteResult, error)
}

func (s lifecycleStore) Insert(in dto.TaskCreate, parent string) (Handle, error) {
	return s.insert(in, parent)
}
func (s lifecycleStore) Delete(id string, opts dto.TaskDeleteOptions) (dto.TaskDeleteResult, error) {
	return s.remove(id, opts)
}
func (s lifecycleStore) ApplyPause(string) (string, error) { return "", nil }

type lifecycleRunner struct {
	begin   func(string) (func(), bool)
	run     func(context.Context, Handle)
	stop    func(string)
	restore func(context.Context, int64)
}

func (r lifecycleRunner) BeginOperation(id string) (func(), bool) { return r.begin(id) }
func (r lifecycleRunner) Run(ctx context.Context, h Handle)       { r.run(ctx, h) }
func (r lifecycleRunner) StopTask(id string)                      { r.stop(id) }

func (r lifecycleRunner) RestoreTask(ctx context.Context, id int64) { r.restore(ctx, id) }

func TestCreationPublishesOnlyAfterCommit(t *testing.T) {
	r := &Registry{}
	r.Write(func(w Writer) { w.Put(fixtureHandle("1")); w.SetActive("1") })
	in := dto.TaskCreate{Description: "description", Goal: "goal", CompanyIDs: []int64{8}}
	failure := errors.New("insert failed")
	insertErr := failure
	r.execution = &Execution{
		Storage: lifecycleStore{insert: func(got dto.TaskCreate, parent string) (Handle, error) {
			require.Equal(t, in, got)
			require.Equal(t, "1", parent)
			require.False(t, r.state().companyMu.TryLock())
			require.Equal(t, "1", r.ActiveID())
			require.False(t, r.Exists("7"))
			return fixtureHandle("7"), insertErr
		}},
	}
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
	require.Equal(t, fixtureHandle("7").Info(), created.Info())
	require.True(t, r.state().companyMu.TryLock())
	r.state().companyMu.Unlock()
}

func TestCreatedTaskStaysBoundToOriginalInstance(t *testing.T) {
	original := NewHandle(dto.TaskInfo{ID: "7", ExplorationID: 70}, LifecycleSnapshot{}, LLMState{}, nil)
	restored := NewHandle(dto.TaskInfo{ID: "7", ExplorationID: 71}, LifecycleSnapshot{}, LLMState{}, nil)
	r := &Registry{}
	deleting := true
	releases := 0
	r.execution = &Execution{
		Storage: lifecycleStore{insert: func(dto.TaskCreate, string) (Handle, error) { return original, nil }},
		Runner: lifecycleRunner{begin: func(id string) (func(), bool) {
			require.Equal(t, "7", id)
			if deleting {
				return nil, false
			}
			return func() { releases++ }, true
		}},
		Admission: Admission{Admit: func(task Handle, mode string) (bool, error) {
			require.Same(t, original, task)
			require.Equal(t, "bootstrap", mode)
			return false, errors.New("stale task")
		}},
	}
	created, err := r.CreateTask(dto.TaskCreate{}, "")
	require.NoError(t, err)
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
			r := &Registry{}
			r.Write(func(w Writer) { w.Put(fixtureHandle("7")); w.Put(fixtureHandle("8")); w.SetActive("7") })
			events := ""
			record := func(event, id string) {
				require.Equal(t, "7", id)
				if events != "" {
					events += " "
				}
				events += event
			}
			var drainCtx context.Context
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			opts := dto.TaskDeleteOptions{DeleteFiles: true}
			r.execution = &Execution{
				BeginDelete: func(id string) bool { record("begin", id); return tc.name != "duplicate" },
				AbortDelete: func(id string) { record("abort", id) },
				Drain: Drain{
					CancelChat: func(id string) { record("cancel", id) },
					WaitIdle: func(c context.Context, id string) error {
						record("wait", id)
						drainCtx = c
						deadline, _ := ctx.Deadline()
						got, _ := c.Deadline()
						require.Equal(t, deadline, got)
						if tc.name == "busy" {
							return context.DeadlineExceeded
						}
						return nil
					},
					SideQuestions: func(c context.Context, id string) error {
						record("side", id)
						require.Same(t, drainCtx, c)
						if tc.name == "side" {
							return errors.New("side failed")
						}
						return nil
					},
				},
				Storage: lifecycleStore{remove: func(id string, got dto.TaskDeleteOptions) (dto.TaskDeleteResult, error) {
					record("delete", id)
					require.Equal(t, opts, got)
					require.True(t, r.Exists(id))
					return dto.TaskDeleteResult{Deleted: id, FilesDeleted: true, AssetsDetached: 2}, tc.storeErr
				}},
				Runner: lifecycleRunner{stop: func(id string) {
					record("stop", id)
					require.False(t, r.Exists(id))
					require.Equal(t, "8", r.ActiveID())
				}},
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
