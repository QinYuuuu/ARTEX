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

type lifecycleAdmission struct {
	admit  func(Handle, string) (bool, error)
	resume func(Handle, func(LifecycleState) error) (bool, error)
	begin  func(string) bool
	abort  func(string)
}

func (a lifecycleAdmission) Admit(t Handle, mode string) (bool, error) { return a.admit(t, mode) }
func (a lifecycleAdmission) ResumePaused(t Handle, validate func(LifecycleState) error) (bool, error) {
	return a.resume(t, validate)
}
func (a lifecycleAdmission) BeginDelete(id string) bool { return a.begin(id) }
func (a lifecycleAdmission) AbortDelete(id string)      { a.abort(id) }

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
	r.write(func(w registryWriter) { w.Put(fixtureHandle("1")); w.SetActive("1") })
	in := dto.TaskCreate{Description: "description", Goal: "goal", CompanyIDs: []int64{8}}
	failure := errors.New("insert failed")
	insertErr := failure
	commit := func() (dto.TaskInitialState, error) {
		require.False(t, r.state().companyMu.TryLock())
		require.Equal(t, "1", r.ActiveID())
		require.False(t, r.Exists("7"))
		return dto.TaskInitialState{Info: dto.TaskInfo{ID: "7", Description: in.Description, Goal: in.Goal, ParentRef: "1"}}, insertErr
	}
	r.execution = &execution{}
	_, err := r.CommitCreation(true, commit)
	require.ErrorIs(t, err, failure)
	require.False(t, r.Exists("7"))
	require.True(t, r.state().companyMu.TryLock())
	r.state().companyMu.Unlock()
	insertErr = nil
	created, err := r.CommitCreation(true, commit)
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
	restored := NewHandle(dto.TaskInfo{ID: "7", ExplorationID: 71}, LifecycleSnapshot{}, LLMState{}, nil)
	r := &taskRegistry{}
	deleting := true
	releases := 0
	r.execution = &execution{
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
	created, err := r.CommitCreation(false, func() (dto.TaskInitialState, error) {
		return dto.TaskInitialState{Info: dto.TaskInfo{ID: "7", ExplorationID: 70}}, nil
	})
	require.NoError(t, err)
	original = r.Resolve("7")
	_, ok := created.BeginOperation()
	require.False(t, ok)
	deleting = false
	release, ok := created.BeginOperation()
	require.True(t, ok)
	release()
	r.write(func(w registryWriter) { w.Put(restored) })
	_, ok = created.BeginOperation()
	require.False(t, ok)
	require.Equal(t, 2, releases)
	require.EqualValues(t, 70, created.Snapshot().Info.ExplorationID)
	_, err = created.Admit("bootstrap")
	require.EqualError(t, err, "stale task")
}

func TestDeleteDrainAndStop(t *testing.T) {
	r := &taskRegistry{}
	r.write(func(w registryWriter) { w.Put(fixtureHandle("7")); w.Put(fixtureHandle("8")); w.SetActive("7") })
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	wantDeadline, _ := ctx.Deadline()
	var events []string
	r.execution = &execution{
		Drain: drain{
			Runs: newRuns(),
			Chat: drainChat{
				cancel: func(id string, cause error) {
					require.Equal(t, "7", id)
					require.ErrorIs(t, cause, apperrors.AbortTaskDeleted)
					events = append(events, "cancel")
				},
				busy: func(string) bool { events = append(events, "wait"); return false },
			},
			SideQuestions: func(c context.Context, id string) error {
				events = append(events, "side")
				deadline, _ := c.Deadline()
				require.Equal(t, wantDeadline, deadline)
				return nil
			},
		},
		Engine: &controlEngine{lifecycleRunner: lifecycleRunner{stop: func(id string) {
			events = append(events, "stop")
			require.False(t, r.Exists(id))
			require.Equal(t, "8", r.ActiveID())
		}}},
		EvictAgents: func(string) { events = append(events, "evict") },
	}
	require.NoError(t, r.DrainTask(ctx, "7", "busy"))
	r.Forget("7", 7)
	r.StopExecution("7")
	require.Equal(t, []string{"cancel", "wait", "side", "stop", "evict"}, events)
}
