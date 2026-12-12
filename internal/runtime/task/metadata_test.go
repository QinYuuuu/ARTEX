package task

import (
	"errors"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

type metadataHandle struct {
	fixtureHandle
	metadata  dto.TaskMetadata
	onPublish func()
}

func (h *metadataHandle) SetMetadata(metadata dto.TaskMetadata) {
	if h.onPublish != nil {
		h.onPublish()
	}
	h.metadata = metadata
}

func TestMetadataPublicationOrder(t *testing.T) {
	var r Registry
	before := dto.TaskMetadata{Name: "before"}
	after := dto.TaskMetadata{Name: "after", PinnedAt: 100}
	task := &metadataHandle{fixtureHandle: "7", metadata: before}
	r.Write(func(tasks Writer) { tasks.Put(task) })

	// The state lock orders the entire write with category and lifecycle changes.
	// The membership lock must be free during both storage and handle updates.
	checkLocks := func() {
		t.Helper()
		require.False(t, r.stateMu.TryLock())
		require.True(t, r.mu.TryLock())
		r.mu.Unlock()
	}
	committed := false
	task.onPublish = func() {
		checkLocks()
		require.True(t, committed)
	}
	published, err := r.CommitMetadata("7", func() (*dto.TaskMetadata, error) {
		checkLocks()
		require.Equal(t, before, task.metadata)
		committed = true
		return &after, nil
	})
	require.NoError(t, err)
	require.True(t, published)
	require.Equal(t, after, task.metadata)
	require.True(t, r.stateMu.TryLock())
	r.stateMu.Unlock()
}

func TestMetadataSkipsFailedOrMissingTasks(t *testing.T) {
	failure := errors.New("write failed")
	after := &dto.TaskMetadata{Name: "after"}
	for _, tc := range []struct {
		name, id string
		row      *dto.TaskMetadata
		err      error
		remove   bool
	}{
		{"failed commit", "7", after, failure, false},
		{"missing row", "7", nil, nil, false},
		{"removed during commit", "7", after, nil, true},
		{"no active fallback", "active", after, nil, false},
		{"exact id", "007", after, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r Registry
			before := dto.TaskMetadata{Name: "before", PinnedAt: 100}
			task := &metadataHandle{fixtureHandle: "7", metadata: before}
			r.Write(func(tasks Writer) { tasks.Put(task); tasks.SetActive("7") })
			published, err := r.CommitMetadata(tc.id, func() (*dto.TaskMetadata, error) {
				if tc.remove {
					r.Write(func(tasks Writer) { tasks.Delete("7") })
				}
				return tc.row, tc.err
			})
			require.ErrorIs(t, err, tc.err)
			require.False(t, published)
			require.Equal(t, before, task.metadata)
			require.True(t, r.stateMu.TryLock())
			r.stateMu.Unlock()
		})
	}
}
