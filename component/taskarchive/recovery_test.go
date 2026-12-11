package taskarchive

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestArchiveRecoveryRunsAllStepsAndGatesWorker(t *testing.T) {
	for _, failed := range []string{"", "jobs", "staging", "restore", "deletes"} {
		t.Run("failure_"+failed, func(t *testing.T) {
			var calls []string
			step := func(name string) func() error {
				return func() error {
					calls = append(calls, name)
					if name == failed {
						return errors.New("recovery failed")
					}
					return nil
				}
			}
			ready := recoverTaskArchives(step("jobs"), step("staging"), step("restore"), step("deletes"))
			require.Equal(t, []string{"jobs", "staging", "restore", "deletes"}, calls)
			require.Equal(t, failed == "" || failed == "jobs", ready)
		})
	}
}
