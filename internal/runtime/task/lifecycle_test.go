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
	insert func(dto.TaskCreate) (Handle, error)
	remove func(string, dto.TaskDeleteOptions) (dto.TaskDeleteResult, error)
}

func (s lifecycleStore) Insert(in dto.TaskCreate) (Handle, error) { return s.insert(in) }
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
func (r lifecycleRunner) RunHandle(ctx context.Context, h Handle) { r.run(ctx, h) }
func (r lifecycleRunner) StopTask(id string)                      { r.stop(id) }

func (r lifecycleRunner) RestoreTask(ctx context.Context, id int64) { r.restore(ctx, id) }

func TestCreationPublishesBeforeBootstrap(t *testing.T) {
	r := &Registry{}
	r.Write(func(w Writer) { w.Put(fixtureHandle("1")); w.SetActive("1") })
	first := true
	in := dto.TaskCreate{Description: "description", Goal: "goal", CompanyIDs: []int64{8}, SeedFirstIntent: &first}
	failure := errors.New("insert failed")
	var events []string
	var insertErr error
	r.execution = &Execution{
		Storage: lifecycleStore{insert: func(got dto.TaskCreate) (Handle, error) {
			require.Equal(t, in, got)
			require.False(t, r.state().companyMu.TryLock())
			require.Equal(t, "1", r.ActiveID())
			require.False(t, r.Exists("7"))
			events = append(events, "insert")
			return fixtureHandle("7"), insertErr
		}},
		Runner: lifecycleRunner{begin: func(id string) (func(), bool) {
			require.True(t, r.state().companyMu.TryLock())
			r.state().companyMu.Unlock()
			require.Equal(t, "7", id)
			require.Equal(t, id, r.ActiveID())
			events = append(events, "begin")
			return func() { events = append(events, "release") }, true
		}},
		Admission: Admission{
			Prepare: func(h Handle, text string, seed bool) {
				require.Equal(t, fixtureHandle("7"), h)
				require.Equal(t, "description goal", text)
				require.True(t, seed)
				events = append(events, "prepare")
			},
			Admit: func(h Handle, mode string) (bool, error) {
				require.Equal(t, "bootstrap", mode)
				events = append(events, "admit")
				return false, errors.New("admission failed after commit")
			},
		},
	}
	insertErr = failure
	_, err := r.CreateTask(in)
	require.ErrorIs(t, err, failure)
	require.Equal(t, []string{"insert"}, events)
	require.True(t, r.state().companyMu.TryLock())
	r.state().companyMu.Unlock()
	insertErr = nil
	events = nil
	out, err := r.CreateTask(in)
	require.NoError(t, err)
	require.Equal(t, "7", out.Info.ID)
	require.Equal(t, []string{"insert", "begin", "prepare", "release", "admit"}, events)
}

func TestBootstrapRejectsDeletingTask(t *testing.T) {
	runner := lifecycleRunner{begin: func(string) (func(), bool) { return nil, false }}
	b := Admission{
		Prepare: func(Handle, string, bool) { t.Fatal("prepared a deleting task") },
		Admit:   func(Handle, string) (bool, error) { t.Fatal("admitted a deleting task"); return false, nil },
	}
	b.Launch(runner, fixtureHandle("7"), "", false)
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
