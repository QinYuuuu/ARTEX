package explorationruntime

import (
	"sync"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestActivitySubscriptionsAreIsolatedAndReleaseOnce(t *testing.T) {
	b := NewBroadcaster()
	first, release := b.Subscribe("a")
	second, stop := b.Subscribe("a")
	other, closeOther := b.Subscribe("b")
	b.Publish("a", db.Activity{ID: 7})
	require.EqualValues(t, 7, (<-first).ID)
	require.EqualValues(t, 7, (<-second).ID)
	require.Empty(t, other)
	release()
	release()
	_, ok := <-first
	require.False(t, ok)
	b.Publish("a", db.Activity{ID: 8})
	require.EqualValues(t, 8, (<-second).ID)
	stop()
	closeOther()
	require.Empty(t, b.subs)
}

func TestSlowSubscriberAndConcurrentUnsubscribe(t *testing.T) {
	b := NewBroadcaster()
	slow, release := b.Subscribe("a")
	require.Equal(t, 256, cap(slow))
	for i := range cap(slow) {
		b.Publish("a", db.Activity{ID: int64(i)})
	}
	live, stop := b.Subscribe("a")
	b.Publish("a", db.Activity{ID: 500})
	require.EqualValues(t, 500, (<-live).ID)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			b.Publish("a", db.Activity{ID: 501})
			release()
			stop()
		})
	}
	wg.Wait()
	require.Empty(t, b.subs)
	require.Len(t, slow, cap(slow))
}
