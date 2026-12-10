package db

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestChatMentionStoreWithoutDatabase(t *testing.T) {
	_, err := (&chatMentionStore{}).Search(t.Context(), "", "", "")
	require.ErrorIs(t, err, ErrChatMentionUnavailable)
}
