package llmprofile

import (
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestReadyReadsCurrentProfileForEachBinding(t *testing.T) {
	store := mockdb.NewMockLLMStore(t)
	id := int64(9)
	mock.InOrder(
		store.EXPECT().ProfileByID(id).Return(nil, nil).Once(),
		store.EXPECT().ProfileByID(id).Return(&db.LLMProfile{APIKey: " key "}, nil).Once(),
		store.EXPECT().ProfileByID(id).Return(&db.LLMProfile{APIKey: " \n "}, nil).Once(),
	)
	require.False(t, Ready(nil, id))
	require.False(t, Ready(store, id))
	require.True(t, Ready(store, id))
	require.False(t, Ready(store, id))
}
