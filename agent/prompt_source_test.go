package agent

import (
	"sync"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/norma/harness"
	"github.com/stretchr/testify/require"
)

func TestPromptSourceIsPerInstanceAndRun(t *testing.T) {
	t.Parallel()
	const runs = 20
	options := mockcomponent.NewMockAgentOptions(t)
	options.EXPECT().RunPrompts("one").Return(dto.AgentPrompts{System: "first"}).Once()
	options.EXPECT().RunPrompts("one").Return(dto.AgentPrompts{System: "edited"}).Times(runs)
	options.EXPECT().RunPrompts("two").Return(dto.AgentPrompts{System: "second"}).Times(runs)
	options.EXPECT().RunPrompts("missing").Return(dto.AgentPrompts{}).Once()
	otherOptions := mockcomponent.NewMockAgentOptions(t)
	otherOptions.EXPECT().RunPrompts("one").Return(dto.AgentPrompts{System: "other"}).Once()

	var shared, other ChatAgent
	shared.SetAgentOptions(options)
	other.SetAgentOptions(otherOptions)
	first := shared.promptsFor("one")
	require.Equal(t, "first", first.System)
	require.Equal(t, "other", other.promptsFor("one").System)
	require.Empty(t, shared.promptsFor("missing").System)

	var wg sync.WaitGroup
	for range runs {
		for key, want := range map[string]string{"one": "edited", "two": "second"} {
			wg.Go(func() {
				p := shared.promptsFor(key)
				if p.key != key || p.System != want {
					t.Errorf("unexpected configuration for %q", key)
				}
			})
		}
	}
	wg.Wait()
}

func TestRunPromptsSettlementDefaultsAndDeadline(t *testing.T) {
	t.Parallel()
	p := runPrompts{key: "custom"}
	p.WrapupPrompt = "   "
	p.WrapupMaxTurns = -1
	plain := p.wrapupSettlementForTask(nil, true)
	require.Equal(t, WrapupDefault("custom"), plain.Prompt)
	require.Equal(t, WrapupTurnsDefault("custom"), plain.MaxTurns)
	require.Nil(t, plain.PromptByReason)

	p.WrapupPrompt, p.WrapupMaxTurns = "normal", 7
	p.TaskTimeoutWrapupPrompt, p.TaskTimeoutWrapupMaxTurns = "deadline", 4
	normal := p.wrapupSettlementForTask([]string{"disabled"}, false)
	require.Equal(t, "normal", normal.Prompt)
	require.Equal(t, 7, normal.MaxTurns)
	require.Equal(t, []string{"disabled"}, normal.DisabledTools)
	require.Nil(t, normal.PromptByReason)
	deadline := p.wrapupSettlementForTask(nil, true)
	require.Equal(t, 4, deadline.MaxTurns)
	require.Equal(t, "deadline", deadline.PromptByReason[harness.ReasonTimeout])
	require.Equal(t, "normal", deadline.PromptByReason[harness.ReasonMaxTurns])
	p.TaskTimeoutWrapupMaxTurns = 0
	require.Equal(t, 7, p.wrapupSettlementForTask(nil, true).MaxTurns)
	p.TaskTimeoutWrapupPrompt = "  "
	require.Nil(t, p.wrapupSettlementForTask(nil, true).PromptByReason)
}
