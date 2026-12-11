package taskruntime

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type companyHandle struct {
	fixtureHandle
	ids []int64
}

func (h *companyHandle) UpdateCompanyIDs(update func([]int64) []int64) { h.ids = update(h.ids) }

func TestCompanyDeletionPublishesOnlyAfterCommit(t *testing.T) {
	r := &Registry{}
	linked := &companyHandle{fixtureHandle: "linked", ids: []int64{7, 8, 7}}
	empty := &companyHandle{fixtureHandle: "empty"}
	r.Write(func(tasks Writer) { tasks.Put(linked); tasks.Put(empty) })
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
	r := &Registry{}
	unlock := r.LockCompanyChange()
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
	r.Write(func(tasks Writer) { tasks.Put(task) })
	release()
	require.NoError(t, <-finished)
	require.Equal(t, []int64{8}, task.ids, "delete must see the newly published task")
}
