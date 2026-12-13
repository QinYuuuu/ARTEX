package startup

import (
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
)

func TestSeedPromptsUsesAgentStore(t *testing.T) {
	store := mockdb.NewMockAgentStore(t)
	var id int64
	for key, template := range agent.BuiltinPromptSeeds() {
		id++
		store.EXPECT().GetAgentByKey(key).Return(&db.Agent{ID: id}, nil).Once()
		store.EXPECT().SeedPromptIfEmpty(id, template).Return(nil).Once()
	}
	SeedPrompts(store)
}
