package task

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/require"
)

func TestRunsAbortDeleteReopensAndWakesOnlyRunningTasks(t *testing.T) {
	runs := NewRuns()
	task := NewHandle(dto.TaskInfo{ID: "7"}, LifecycleSnapshot{}, LLMState{}, nil)
	id := task.TaskID()
	runs.Registry = &Registry{}
	runs.Registry.Write(func(w Writer) { w.Put(task) })
	exec := runs.ExecContext(t.Context(), id)
	require.True(t, runs.BeginDelete(id))
	require.ErrorIs(t, context.Cause(exec), apperrors.AbortTaskDeleted)
	runs.AbortDelete(id, true)
	require.True(t, runs.IsPaused(id))
	require.Empty(t, task.Wakeups())
	require.True(t, runs.BeginDelete(id))
	runs.AbortDelete(id, false)
	require.False(t, runs.IsPaused(id))
	require.Len(t, task.Wakeups(), 1)
	require.NoError(t, runs.ExecContext(t.Context(), id).Err())
	runs.StopTask(id, nil)
}

func TestRunsStartOnceAndDrainBeforeCleanup(t *testing.T) {
	runs := NewRuns()
	task := NewHandle(dto.TaskInfo{ID: "7"}, LifecycleSnapshot{}, LLMState{}, nil)
	id := task.TaskID()
	var starts, exits atomic.Int32
	var wg sync.WaitGroup
	loop := func(ctx context.Context) {
		<-ctx.Done()
		exits.Add(1)
	}
	for range 16 {
		wg.Go(func() {
			runs.StartLoops(t.Context(), task, func() { starts.Add(1) }, loop, loop)
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, starts.Load())
	require.True(t, runs.Started(id))
	require.True(t, runs.BeginDelete(id))
	runs.StopTask(id, func() {
		require.EqualValues(t, 2, exits.Load())
		require.True(t, runs.IsDeleting(id))
		require.False(t, runs.BeginTaskOperation(id))
		require.False(t, runs.StartLoops(t.Context(), task, nil, loop))
	})
	require.False(t, runs.IsDeleting(id))
	require.False(t, runs.Started(id))
	require.Empty(t, runs.runtimes)
	require.Empty(t, runs.executions)
}
