package startup

import (
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestRecoveryRequiresPreparedDatabase(t *testing.T) {
	require.Nil(t, db.GetDB())
	require.ErrorIs(t, RecoverInterruptedRetests(t.Context()), db.ErrDBUninitialized)
}
