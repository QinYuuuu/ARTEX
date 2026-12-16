package skillsync

import (
	"context"
	"testing"

	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestSourceLocalAndManaged(t *testing.T) {
	ops := mockruntime.NewMockSkillOperations(t)
	s := source{ops}
	ops.EXPECT().Available().Return(false).Once()
	_, ok := s.Status()
	require.False(t, ok)
	ops.EXPECT().Root().Return("local").Once()
	require.Equal(t, "local", s.Root())
	ops.EXPECT().Available().Return(true).Once()
	ops.EXPECT().Status().Return(dto.SkillSyncStatus{Managed: true}).Once()
	status, ok := s.Status()
	require.True(t, ok)
	require.True(t, status.Managed)
	ops.EXPECT().Start(context.Background()).Return(ErrBusy).Once()
	require.ErrorIs(t, s.Start(), ErrBusy)
}
