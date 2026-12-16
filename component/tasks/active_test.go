package tasks

import (
	"testing"

	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestSetActiveSelectionAndExecution(t *testing.T) {
	for _, tc := range []struct {
		name           string
		queued, exists bool
	}{
		{"runnable", false, true},
		{"queued", true, true},
		{"removed after selection", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := mockruntime.NewMockTaskRegistry(t)
			engine := mockruntime.NewMockEngine(t)
			selected := registry.EXPECT().SelectActive("7").Return(true).Once()
			checked := registry.EXPECT().TaskQueued("7").Return(tc.queued, tc.exists).Once()
			mock.InOrder(selected, checked)
			if tc.exists && !tc.queued {
				engine.EXPECT().RunTask("7").Once().NotBefore(checked)
			}
			s := &service{registry: registry, engine: engine}
			require.NoError(t, s.SetActive(t.Context(), "7"))
		})
	}
}

func TestSetActiveUnknownTask(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	s := &service{registry: registry}
	for _, id := range []string{"", "missing", " 7 ", "007"} {
		registry.EXPECT().SelectActive(id).Return(false).Once()
		err := s.SetActive(t.Context(), id)
		require.Equal(t, apperrors.New(apperrors.NotFound, "task not found"), err)
	}
}
