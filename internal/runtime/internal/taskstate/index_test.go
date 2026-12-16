package taskstate

import (
	"fmt"
	"sync"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestIndexPublicationIsAtomic(t *testing.T) {
	var index Index
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 100 {
				handle := NewHandle(dto.TaskInfo{ID: fmt.Sprintf("%d-%d", i, j)}, dto.TaskLifecycle{}, dto.TaskLLMState{}, nil)
				index.Write(func(tasks Writer) {
					tasks.Delete(tasks.ActiveID())
					tasks.Put(handle)
					tasks.SetActive(handle.TaskID())
				})
				index.Read(func(tasks View) {
					items := tasks.List()
					if len(items) != 1 || tasks.Active() != items[0] {
						t.Error("reader observed a partially published selection")
					}
					// A caller owns this slice, not registry membership.
					items[0] = nil
					if tasks.Active() == items[0] {
						t.Error("List exposed registry storage")
					}
				})
			}
		}()
	}
	wg.Wait()
}

func TestIndexCommitAndRemoval(t *testing.T) {
	var index Index
	first := NewHandle(dto.TaskInfo{ID: "1"}, dto.TaskLifecycle{}, dto.TaskLLMState{}, nil)
	second := NewHandle(dto.TaskInfo{ID: "2"}, dto.TaskLifecycle{SourceTaskIDs: []int64{1, 3}}, dto.TaskLLMState{}, nil)
	index.Write(func(w Writer) {
		w.Put(first)
		w.Put(second)
		w.SetActive("1")
	})
	require.Same(t, first, index.Resolve("active"))
	require.Nil(t, index.Exact("active"))
	require.True(t, index.CommitTaskLLMState("1", dto.TaskLLMState{ChainRevision: 7}))
	require.EqualValues(t, 7, first.TaskLLMState().ChainRevision)
	index.WithAdmission(func() {
		require.False(t, index.admissionMu.TryLock())
		require.NoError(t, index.WithStateChange(func() error {
			require.False(t, index.stateMu.TryLock())
			require.True(t, index.mu.TryLock())
			index.mu.Unlock()
			index.PublishLifecycle("1", func(l *dto.TaskLifecycle) { l.Status = "done" })
			return nil
		}))
	})
	require.Equal(t, "done", index.LifecycleStatus("1"))
	index.Forget("1", 1)
	require.False(t, index.CommitTaskLLMState("1", dto.TaskLLMState{ChainRevision: 8}))
	require.EqualValues(t, 7, first.TaskLLMState().ChainRevision)
	require.Same(t, second, index.Resolve(""))
	require.Equal(t, []int64{3}, second.SnapshotLifecycle().SourceTaskIDs)
	require.Equal(t, []Handle{second}, index.Ordered())
}
