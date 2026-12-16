package task

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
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
	store := mockdb.NewMockTaskStore(t)
	r := &taskRegistry{execution: &execution{Scheduler: &scheduler{Store: store}}}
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
	pinnedAt := time.Unix(100, 987654321)
	patch := dto.TaskMetadataPatch{Name: new("after"), Pinned: new(true)}
	store.EXPECT().UpdateTask(int64(7), db.TaskPatch{Name: patch.Name, Pinned: patch.Pinned}).Run(func(int64, db.TaskPatch) {
		checkLocks()
		require.Equal(t, before, task.metadata)
		committed = true
	}).Return(&db.Task{Name: "after", PinnedAt: &pinnedAt}, nil).Once()
	published, err := r.CommitMetadata("7", patch)
	require.NoError(t, err)
	require.True(t, published)
	require.Equal(t, after, task.metadata)
	r.state().LockStateChange()()
}

func TestMetadataSkipsFailedOrMissingTasks(t *testing.T) {
	failure := errors.New("write failed")
	after := &db.Task{Name: "after"}
	for _, tc := range []struct {
		name, id string
		row      *db.Task
		err      error
		remove   bool
	}{
		{"failed commit", "7", after, failure, false},
		{"missing row", "7", nil, nil, false},
		{"removed during commit", "7", after, nil, true},
		{"no active fallback", "active", after, nil, false},
		{"exact id", "007", after, nil, false},
		{"zero id", "0", nil, nil, false},
		{"negative id", "-1", nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := mockdb.NewMockTaskStore(t)
			r := &taskRegistry{execution: &execution{Scheduler: &scheduler{Store: store}}}
			before := dto.TaskMetadata{Name: "before", PinnedAt: 100}
			task := &metadataHandle{fixtureHandle: "7", metadata: before}
			r.state().Write(func(tasks taskstate.Writer) { tasks.Put(task); tasks.SetActive("7") })
			if tc.id == "7" {
				store.EXPECT().UpdateTask(int64(7), db.TaskPatch{}).Run(func(int64, db.TaskPatch) {
					if tc.remove {
						r.state().Write(func(tasks taskstate.Writer) { tasks.Delete("7") })
					}
				}).Return(tc.row, tc.err).Once()
			}
			published, err := r.CommitMetadata(tc.id, dto.TaskMetadataPatch{})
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
			store := mockdb.NewMockTaskCategoryStore(t)
			r := &taskRegistry{execution: &execution{categories: store}}
			r.state().Write(func(tasks taskstate.Writer) { tasks.Put(task); tasks.Put(other); tasks.Put(empty) })
			var err error
			if tc.category == nil {
				store.EXPECT().Delete(t.Context(), id).Run(func(context.Context, int64) {
					require.Equal(t, "before", task.name)
				}).Return(true, tc.failure).Once()
				_, err = r.DeleteCategory(t.Context(), id)
			} else {
				store.EXPECT().Rename(t.Context(), id, "after").Run(func(context.Context, int64, string) {
					require.Equal(t, "before", task.name)
				}).Return(&db.TaskCategory{ID: id, Name: "after"}, tc.failure).Once()
				var got *dto.TaskCategory
				got, err = r.RenameCategory(t.Context(), id, "after")
				if err == nil {
					require.Equal(t, tc.category, got)
				}
			}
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
	store := mockdb.NewMockTaskCategoryStore(t)
	r := &taskRegistry{execution: &execution{categories: store}}
	id, nextID := int64(3), int64(4)
	task := &categoryHandle{fixtureHandle: "task", id: &id, name: "before"}
	r.state().Write(func(tasks taskstate.Writer) { tasks.Put(task) })
	unlock := r.state().LockStateChange()
	var once sync.Once
	release := func() { once.Do(unlock) }
	t.Cleanup(release)
	started, committed, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	store.EXPECT().Rename(t.Context(), id, "renamed").Run(func(context.Context, int64, string) {
		close(committed)
	}).Return(&db.TaskCategory{ID: id, Name: "renamed"}, nil).Once()
	go func() {
		close(started)
		_, err := r.RenameCategory(t.Context(), id, "renamed")
		done <- err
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
	store := mockdb.NewMockTaskCategoryStore(t)
	r := &taskRegistry{execution: &execution{categories: store}}
	r.state().Write(func(tasks taskstate.Writer) { tasks.Put(task) })
	entered, finish := make(chan struct{}), make(chan struct{})
	renamed := make(chan error, 1)
	store.EXPECT().Rename(t.Context(), id, "renamed").Run(func(context.Context, int64, string) {
		close(entered)
		<-finish
	}).Return(&db.TaskCategory{ID: id, Name: "renamed"}, nil).Once()
	go func() {
		_, err := r.RenameCategory(t.Context(), id, "renamed")
		renamed <- err
	}()
	<-entered
	// Reassignment must observe the completed rename before doing its own write.
	// It uses the same owner and lock even though the HTTP components are separate.
	observed := make(chan string, 1)
	started, assigned := make(chan struct{}), make(chan error, 1)
	store.EXPECT().SetTask(t.Context(), int64(7), &nextID).Run(func(context.Context, int64, *int64) {
		observed <- task.name
	}).Return(&db.TaskCategory{ID: nextID, Name: "next"}, nil).Once()
	go func() {
		close(started)
		assigned <- r.AssignCategory(t.Context(), "7", &nextID)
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
			store := mockdb.NewMockTaskCategoryStore(t)
			r := &taskRegistry{execution: &execution{categories: store}}
			r.state().Write(func(tasks taskstate.Writer) { tasks.Put(first); tasks.Put(second); tasks.Put(unchanged) })
			target, name := &next, "next"
			if mode == "clear" {
				target, name = nil, ""
			}
			var failure error
			if mode == "failure" {
				failure = errors.New("commit failed")
			}
			var row *db.TaskCategory
			if target != nil {
				row = &db.TaskCategory{ID: next, Name: name, TaskCount: 2}
			}
			store.EXPECT().SetTasks(t.Context(), []int64{7, 8, 9, 10}, target).Run(func(context.Context, []int64, *int64) {
				require.Equal(t, "before", first.name)
			}).Return([]int64{7, 8, 10}, row, failure).Once()
			keys, category, err := r.AssignCategories(t.Context(), []string{"7", "8", "9", "10"}, target)
			if err == nil {
				require.Equal(t, []string{"7", "8", "10"}, keys)
				if target == nil {
					require.Nil(t, category)
				} else {
					require.Equal(t, &dto.TaskCategory{ID: next, Name: name, TaskCount: 2}, category)
				}
			}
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
	store := mockdb.NewMockCompanyStore(t)
	r := &taskRegistry{execution: &execution{companies: store}}
	linked := &companyHandle{fixtureHandle: "linked", ids: []int64{7, 8, 7}}
	empty := &companyHandle{fixtureHandle: "empty"}
	r.state().Write(func(tasks taskstate.Writer) { tasks.Put(linked); tasks.Put(empty) })
	failure := errors.New("commit failed")
	store.EXPECT().DeleteCompanyWithAssets(int64(7), true).Return(3, failure).Once()
	n, err := r.CommitCompanyDeletion(7, true)
	require.ErrorIs(t, err, failure)
	require.Zero(t, n)
	require.Equal(t, []int64{7, 8, 7}, linked.ids)
	require.Nil(t, empty.ids)
	store.EXPECT().DeleteCompanyWithAssets(int64(7), false).Run(func(int64, bool) {
		require.Equal(t, []int64{7, 8, 7}, linked.ids)
	}).Return(3, nil).Once()
	n, err = r.CommitCompanyDeletion(7, false)
	require.NoError(t, err)
	require.EqualValues(t, 3, n)
	require.Equal(t, []int64{8}, linked.ids)
	require.Equal(t, []int64{}, empty.ids)
}

func TestCompanyDeletionWaitsForTaskCreationPublication(t *testing.T) {
	store := mockdb.NewMockCompanyStore(t)
	r := &taskRegistry{execution: &execution{companies: store}}
	unlock := r.state().LockCompanyChange()
	var once sync.Once
	release := func() { once.Do(unlock) }
	t.Cleanup(release)
	started, committed, finished := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	store.EXPECT().DeleteCompanyWithAssets(int64(7), false).Run(func(int64, bool) { close(committed) }).Return(0, nil).Once()
	go func() {
		close(started)
		_, err := r.CommitCompanyDeletion(7, false)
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
	store := mockdb.NewMockCompanyStore(t)
	registry := &taskRegistry{execution: &execution{companies: store}}
	registry.state().Write(func(tasks taskstate.Writer) { tasks.Put(task) })
	entered, finish, starting := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var finishOnce sync.Once
	unblock := func() { finishOnce.Do(func() { close(finish) }) }
	t.Cleanup(unblock)
	first, second := make(chan error, 1), make(chan error, 1)
	store.EXPECT().DeleteCompanyWithAssets(int64(7), false).Run(func(int64, bool) {
		close(entered)
		<-finish
	}).Return(0, nil).Once()
	go func() {
		_, err := registry.CommitCompanyDeletion(7, false)
		first <- err
	}()
	<-entered
	observed := make(chan []int64, 1)
	store.EXPECT().DeleteCompanyWithAssets(int64(8), false).Run(func(int64, bool) { observed <- task.ids }).Return(0, nil).Once()
	go func() {
		close(starting)
		_, err := registry.CommitCompanyDeletion(8, false)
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

func TestMissingCategoryDeletionLeavesAssignmentsIntact(t *testing.T) {
	store := mockdb.NewMockTaskCategoryStore(t)
	r := &taskRegistry{execution: &execution{categories: store}}
	id := int64(3)
	task := &categoryHandle{fixtureHandle: "7", id: &id, name: "before"}
	r.state().Write(func(w taskstate.Writer) { w.Put(task) })
	store.EXPECT().Delete(t.Context(), id).Return(false, nil).Once()
	deleted, err := r.DeleteCategory(t.Context(), id)
	require.NoError(t, err)
	require.False(t, deleted)
	require.Equal(t, &id, task.id)
	require.Equal(t, "before", task.name)
}

func TestRegistryWithoutExecutionRejectsWrites(t *testing.T) {
	r := NewRegistry()
	_, err := r.CommitMetadata("7", dto.TaskMetadataPatch{})
	require.ErrorIs(t, err, errExecutionUnavailable)
	_, err = r.RenameCategory(t.Context(), 1, "new")
	require.ErrorIs(t, err, errExecutionUnavailable)
	_, err = r.DeleteCategory(t.Context(), 1)
	require.ErrorIs(t, err, errExecutionUnavailable)
	require.ErrorIs(t, r.AssignCategory(t.Context(), "7", nil), errExecutionUnavailable)
	_, _, err = r.AssignCategories(t.Context(), []string{"7"}, nil)
	require.ErrorIs(t, err, errExecutionUnavailable)
	_, err = r.CommitCompanyDeletion(1, false)
	require.ErrorIs(t, err, errExecutionUnavailable)
}
