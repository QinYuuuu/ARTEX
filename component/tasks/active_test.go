package tasks

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	legacy "github.com/Autumn-27/artex/internal/compat/tasks"
	"github.com/stretchr/testify/require"
)

func TestSetActiveSelectionAndExecution(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		exists   bool
		task     *dto.Task
		want     []string
	}{
		{"runnable", "7", true, &dto.Task{ID: "7"}, []string{"select", "get", "run"}},
		{"queued", "7", true, &dto.Task{ID: "7", Queued: true}, []string{"select", "get"}},
		{"removed after selection", "7", true, nil, []string{"select", "get"}},
		{"unknown", "missing", false, nil, []string{"select"}},
		{"empty", "", false, nil, []string{"select"}},
		{"no normalization", " 7 ", false, nil, []string{"select"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var events []string
			active := "previous"
			s := &service{runtime: legacy.Bindings{
				SetActiveFunc: func(id string) bool {
					require.Equal(t, tc.id, id)
					events = append(events, "select")
					if tc.exists {
						active = id
					}
					return tc.exists
				},
				TaskQueuedFunc: func(id string) (bool, bool) {
					require.Equal(t, tc.id, id)
					events = append(events, "get")
					if tc.task == nil {
						return false, false
					}
					return tc.task.Queued, true
				},
				RunTaskFunc: func(id string) {
					require.Equal(t, tc.id, id)
					require.Equal(t, id, active)
					events = append(events, "run")
				},
			}}
			err := s.SetActive(t.Context(), tc.id)
			if tc.exists {
				require.NoError(t, err)
				require.Equal(t, tc.id, active)
			} else {
				require.EqualError(t, err, "task not found")
				var appErr *apperrors.Error
				require.ErrorAs(t, err, &appErr)
				require.Equal(t, apperrors.NotFound, appErr.Kind)
				require.Equal(t, "previous", active)
			}
			require.Equal(t, tc.want, events)
		})
	}
}
