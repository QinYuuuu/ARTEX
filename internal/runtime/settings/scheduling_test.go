package settings

import (
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestSchedulingSettingsParsePositiveValues(t *testing.T) {
	store := mockdb.NewMockSettingsStore(t)
	check := func(raw string, workers, limit int) {
		t.Helper()
		store.EXPECT().GetSetting("workers").Return(raw, true, nil).Once()
		require.Equal(t, workers, Workers(store), raw)
		store.EXPECT().GetSetting("task_concurrency_enabled").Return(" true\n", true, nil).Once()
		store.EXPECT().GetSetting("task_concurrency_limit").Return(raw, true, nil).Once()
		on, got := ConcurrencyLimit(store)
		require.True(t, on)
		require.Equal(t, limit, got, raw)
	}
	for _, raw := range []string{"", " \n", "invalid", "0", "-1", "1.5", "99999999999999999999999"} {
		check(raw, 3, 5)
	}
	for raw, want := range map[string]int{"1": 1, " 7\n": 7, "+8": 8, "1441": 1441} {
		check(raw, want, want)
	}
}

func TestDisabledConcurrencySkipsLimitRead(t *testing.T) {
	store := mockdb.NewMockSettingsStore(t)
	for _, raw := range []string{"", "1", " 1 ", "TRUE", "false", "0", "invalid"} {
		store.EXPECT().GetSetting("task_concurrency_enabled").Return(raw, true, nil).Once()
		on, limit := ConcurrencyLimit(store)
		require.False(t, on, raw)
		require.Zero(t, limit)
	}
}
