package task

import (
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

type fixtureHandle string

func (h fixtureHandle) TaskID() string                         { return string(h) }
func (h fixtureHandle) UpdateCompanyIDs(func([]int64) []int64) {}

func (h fixtureHandle) UpdateCategory(func(*int64, string) (*int64, string)) {}

func TestRegistryPublicationIsAtomic(t *testing.T) {
	var r Registry
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 100 {
				handle := fixtureHandle(fmt.Sprintf("%d-%d", i, j))
				r.Write(func(tasks Writer) {
					tasks.Delete(tasks.ActiveID())
					tasks.Put(handle)
					tasks.SetActive(handle.TaskID())
				})
				r.Read(func(tasks View) {
					items := tasks.List()
					if len(items) != 1 || tasks.Active() != items[0] {
						t.Error("reader observed a partially published selection")
					}
					// A caller owns this slice, not registry membership.
					items[0] = fixtureHandle("changed")
					if tasks.Active() == items[0] {
						t.Error("List exposed registry storage")
					}
				})
			}
		}()
	}
	wg.Wait()
}

func TestRegistrySelectionAndIsolation(t *testing.T) {
	var first, second Registry
	first.Write(func(tasks Writer) {
		tasks.Put(fixtureHandle("1"))
		require.True(t, tasks.SetActive("1"))
		require.False(t, tasks.SetActive("missing"))
		require.Equal(t, "1", tasks.ActiveID())
	})
	second.Read(func(tasks View) { require.Empty(t, tasks.List()); require.Nil(t, tasks.Active()) })
	first.Read(func(tasks View) { require.Equal(t, fixtureHandle("1"), tasks.Active()) })
	first.Write(func(tasks Writer) {
		require.True(t, tasks.SetActive(""))
		require.Nil(t, tasks.Active())
		require.NotNil(t, tasks.Get("1"))
	})
	require.Same(t, Get(), Get(), "accessing the process registry must not replace it")
}
