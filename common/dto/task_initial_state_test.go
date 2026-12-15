package dto

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTaskLifecycleTimeUnits(t *testing.T) {
	for _, unset := range []*time.Time{nil, {}} {
		require.Zero(t, TaskUnixSeconds(unset))
		require.Zero(t, TaskQueueUnixNano(unset))
	}
	first := time.Unix(1_700_000_000, 123_456_789)
	next := first.Add(time.Nanosecond)
	require.Equal(t, first.Unix(), TaskUnixSeconds(&first))
	require.Equal(t, first.Unix(), TaskUnixSeconds(&next))
	require.Equal(t, first.UnixNano(), TaskQueueUnixNano(&first))
	require.Equal(t, first.UnixNano()+1, TaskQueueUnixNano(&next))
}
