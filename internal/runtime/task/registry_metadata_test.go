package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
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
	var r taskRegistry
	before := dto.TaskMetadata{Name: "before"}
	after := dto.TaskMetadata{Name: "after", PinnedAt: 100}
	task := &metadataHandle{fixtureHandle: "7", metadata: before}
	r.state().Write(func(tasks taskstate.Writer) { tasks.Put(task) })

	// The state lock orders the entire write with category and lifecycle changes.
	// The membership lock must be free during both storage and handle updates.
	checkLocks := func() {
		t.Helper()
		requireLockHeld(t, r.state().LockStateChange)
		requireMembershipUnlocked(t, r.state())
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
	r.state().LockStateChange()()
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
			var r taskRegistry
			before := dto.TaskMetadata{Name: "before", PinnedAt: 100}
			task := &metadataHandle{fixtureHandle: "7", metadata: before}
			r.state().Write(func(tasks taskstate.Writer) { tasks.Put(task); tasks.SetActive("7") })
			published, err := r.CommitMetadata(tc.id, func() (*dto.TaskMetadata, error) {
				if tc.remove {
					r.state().Write(func(tasks taskstate.Writer) { tasks.Delete("7") })
				}
				return tc.row, tc.err
			})
			require.ErrorIs(t, err, tc.err)
			require.False(t, published)
			require.Equal(t, before, task.metadata)
			r.state().LockStateChange()()
		})
	}
}

type categoryHandle struct {
	fixtureHandle
	id   *int64
	name string
}

func (h *categoryHandle) UpdateCategory(update func(*int64, string) (*int64, string)) {
	h.id, h.name = update(h.id, h.name)
}

func TestCategoryCommitBeforePublication(t *testing.T) {
	for _, tc := range []struct {
		name     string
		category *dto.TaskCategory
		failure  error
	}{
		{name: "rename", category: &dto.TaskCategory{ID: 3, Name: "after"}},
		{name: "delete"},
		{name: "failed rename", category: &dto.TaskCategory{ID: 3, Name: "after"}, failure: errors.New("write failed")},
		{name: "failed delete", failure: errors.New("delete failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, otherID := int64(3), int64(4)
			task := &categoryHandle{fixtureHandle: "7", id: &id, name: "before"}
			other := &categoryHandle{fixtureHandle: "8", id: &otherID, name: "other"}
			empty := &categoryHandle{fixtureHandle: "9"}
			r := &taskRegistry{}
			r.state().Write(func(tasks taskstate.Writer) { tasks.Put(task); tasks.Put(other); tasks.Put(empty) })
			err := r.CommitCategoryChange(id, func() (*dto.TaskCategory, error) {
				require.Equal(t, "before", task.name)
				return tc.category, tc.failure
			})
			if tc.failure != nil {
				require.ErrorIs(t, err, tc.failure)
				require.Equal(t, "before", task.name)
				require.Equal(t, &id, task.id)
			} else {
				require.NoError(t, err)
				if tc.category == nil {
					require.Nil(t, task.id)
					require.Empty(t, task.name)
				} else {
					require.Equal(t, "after", task.name)
					require.Equal(t, &id, task.id)
				}
			}
			require.Equal(t, "other", other.name)
			require.Nil(t, empty.id)
			r.state().LockStateChange()()
		})
	}
}

// Classification uses the same ordering lock as metadata writes. The task can
// change categories while the rename is waiting; publication must use its new ID.
func TestCategoryChangeWaitsForStatePublication(t *testing.T) {
	r := &taskRegistry{}
	id, nextID := int64(3), int64(4)
	task := &categoryHandle{fixtureHandle: "task", id: &id, name: "before"}
	r.state().Write(func(tasks taskstate.Writer) { tasks.Put(task) })
	unlock := r.state().LockStateChange()
	var once sync.Once
	release := func() { once.Do(unlock) }
	t.Cleanup(release)
	started, committed, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		close(started)
		done <- r.CommitCategoryChange(id, func() (*dto.TaskCategory, error) {
			close(committed)
			return &dto.TaskCategory{ID: id, Name: "renamed"}, nil
		})
	}()
	<-started
	select {
	case <-committed:
		t.Fatal("rename committed before the preceding state change was published")
	case <-time.After(30 * time.Millisecond):
	}
	task.UpdateCategory(func(*int64, string) (*int64, string) { return &nextID, "next" })
	release()
	require.NoError(t, <-done)
	require.Equal(t, &nextID, task.id)
	require.Equal(t, "next", task.name)
}

func TestCategoryRenameOrderedWithAssignment(t *testing.T) {
	id, nextID := int64(3), int64(4)
	task := &categoryHandle{fixtureHandle: "7", id: &id, name: "before"}
	r := &taskRegistry{}
	r.state().Write(func(tasks taskstate.Writer) { tasks.Put(task) })
	entered, finish := make(chan struct{}), make(chan struct{})
	renamed := make(chan error, 1)
	go func() {
		renamed <- r.CommitCategoryChange(id, func() (*dto.TaskCategory, error) {
			close(entered)
			<-finish
			return &dto.TaskCategory{ID: id, Name: "renamed"}, nil
		})
	}()
	<-entered
	// Reassignment must observe the completed rename before doing its own write.
	// It uses the same owner and lock even though the HTTP components are separate.
	observed := make(chan string, 1)
	started, assigned := make(chan struct{}), make(chan error, 1)
	go func() {
		close(started)
		err := r.CommitCategoryAssignment(&nextID, func() ([]string, string, error) {
			observed <- task.name
			return []string{"7"}, "next", nil
		})
		assigned <- err
	}()
	<-started
	close(finish)
	require.NoError(t, <-renamed)
	require.NoError(t, <-assigned)
	require.Equal(t, "renamed", <-observed)
	require.Equal(t, &nextID, task.id)
	require.Equal(t, "next", task.name)
}

func TestCategoryAssignmentPublishesCommittedTasks(t *testing.T) {
	for _, mode := range []string{"assign", "clear", "failure"} {
		t.Run(mode, func(t *testing.T) {
			previous, next := int64(3), int64(4)
			first := &categoryHandle{fixtureHandle: "7", id: &previous, name: "before"}
			second := &categoryHandle{fixtureHandle: "8", id: &previous, name: "before"}
			unchanged := &categoryHandle{fixtureHandle: "9", id: &previous, name: "before"}
			r := &taskRegistry{}
			r.state().Write(func(tasks taskstate.Writer) { tasks.Put(first); tasks.Put(second); tasks.Put(unchanged) })
			target, name := &next, "next"
			if mode == "clear" {
				target, name = nil, ""
			}
			failure := errors.New("commit failed")
			err := r.CommitCategoryAssignment(target, func() ([]string, string, error) {
				require.Equal(t, "before", first.name)
				if mode == "failure" {
					return []string{"7", "8"}, name, failure
				}
				return []string{"7", "8", "not-loaded"}, name, nil
			})
			if mode == "failure" {
				require.ErrorIs(t, err, failure)
				for _, task := range []*categoryHandle{first, second} {
					require.Equal(t, &previous, task.id)
					require.Equal(t, "before", task.name)
				}
			} else {
				require.NoError(t, err)
				for _, task := range []*categoryHandle{first, second} {
					require.Equal(t, target, task.id)
					require.Equal(t, name, task.name)
				}
				if target != nil {
					*first.id = 10
					require.EqualValues(t, 4, *second.id, "each task owns its category value")
					require.EqualValues(t, 4, next, "publication must not alias the request")
				}
			}
			require.Equal(t, &previous, unchanged.id)
			require.Equal(t, "before", unchanged.name)
			r.state().LockStateChange()()
		})
	}
}

type companyHandle struct {
	fixtureHandle
	ids []int64
}

func (h *companyHandle) UpdateCompanyIDs(update func([]int64) []int64) { h.ids = update(h.ids) }

func TestCompanyDeletionPublishesOnlyAfterCommit(t *testing.T) {
	r := &taskRegistry{}
	linked := &companyHandle{fixtureHandle: "linked", ids: []int64{7, 8, 7}}
	empty := &companyHandle{fixtureHandle: "empty"}
	r.state().Write(func(tasks taskstate.Writer) { tasks.Put(linked); tasks.Put(empty) })
	failure := errors.New("commit failed")
	n, err := r.CommitCompanyDeletion(7, func() (int64, error) { return 3, failure })
	require.ErrorIs(t, err, failure)
	require.Zero(t, n)
	require.Equal(t, []int64{7, 8, 7}, linked.ids)
	require.Nil(t, empty.ids)
	n, err = r.CommitCompanyDeletion(7, func() (int64, error) {
		require.Equal(t, []int64{7, 8, 7}, linked.ids)
		return 3, nil
	})
	require.NoError(t, err)
	require.EqualValues(t, 3, n)
	require.Equal(t, []int64{8}, linked.ids)
	require.Equal(t, []int64{}, empty.ids)
}

func TestCompanyDeletionWaitsForTaskCreationPublication(t *testing.T) {
	r := &taskRegistry{}
	unlock := r.state().LockCompanyChange()
	var once sync.Once
	release := func() { once.Do(unlock) }
	t.Cleanup(release)
	started, committed, finished := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		close(started)
		_, err := r.CommitCompanyDeletion(7, func() (int64, error) {
			close(committed)
			return 0, nil
		})
		finished <- err
	}()
	<-started
	select {
	case <-committed:
		t.Fatal("delete committed while task creation still held the company lock")
	case <-time.After(30 * time.Millisecond):
	}
	task := &companyHandle{fixtureHandle: "new", ids: []int64{7, 8}}
	r.state().Write(func(tasks taskstate.Writer) { tasks.Put(task) })
	release()
	require.NoError(t, <-finished)
	require.Equal(t, []int64{8}, task.ids, "delete must see the newly published task")
}

func TestCompanyDeletionsPublishInCommitOrder(t *testing.T) {
	task := &companyHandle{fixtureHandle: "1", ids: []int64{7, 8}}
	registry := &taskRegistry{}
	registry.state().Write(func(tasks taskstate.Writer) { tasks.Put(task) })
	entered, finish, starting := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var finishOnce sync.Once
	unblock := func() { finishOnce.Do(func() { close(finish) }) }
	t.Cleanup(unblock)
	first, second := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := registry.CommitCompanyDeletion(7, func() (int64, error) {
			close(entered)
			<-finish
			return 0, nil
		})
		first <- err
	}()
	<-entered
	observed := make(chan []int64, 1)
	go func() {
		close(starting)
		_, err := registry.CommitCompanyDeletion(8, func() (int64, error) {
			observed <- task.ids
			return 0, nil
		})
		second <- err
	}()
	<-starting
	select {
	case <-observed:
		t.Fatal("second commit ran before the first publication")
	case <-time.After(30 * time.Millisecond):
	}
	unblock()
	require.NoError(t, <-first)
	require.NoError(t, <-second)
	require.Equal(t, []int64{8}, <-observed)
	require.Empty(t, task.ids)
}
