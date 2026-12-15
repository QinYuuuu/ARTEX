package agent_test

import (
	"sync"
	"sync/atomic"
	"testing"

	mockassembly "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/agent/assembly"
	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/agent"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/stretchr/testify/require"
)

func TestToolAssemblyPerInstanceAndRun(t *testing.T) {
	t.Parallel()
	const runs = 8
	ctx := t.Context()
	base := actool.Build(actool.Spec{Name: "base"})
	var wg sync.WaitGroup
	for _, name := range []string{"first", "second"} {
		assembler := mockassembly.NewMockToolAssembler(t)
		extra := actool.Build(actool.Spec{Name: name})
		info := agent.DeferredInfo{Deferred: []string{name}}
		var closed atomic.Int32
		assembler.EXPECT().Augment(ctx, "chat").Return([]actool.CoreTool{extra}, info, func() {
			closed.Add(1)
		}).Times(runs)
		assembler.EXPECT().Resolve(ctx, "chat", []actool.CoreTool{base, extra}).Return([]actool.CoreTool{extra}).Times(runs)
		var chat agent.ChatAgent
		chat.SetToolAssembler(assembler)
		for range runs {
			wg.Go(func() {
				tools, def, cleanup := chat.AugmentTools(ctx, "chat", []actool.CoreTool{base})
				defer cleanup()
				if len(tools) != 1 || tools[0].Name() != name || len(def.Deferred) != 1 || def.Deferred[0] != name {
					t.Errorf("unexpected assembly for %s: %v, %v", name, tools, def.Deferred)
				}
			})
		}
		t.Cleanup(func() { require.EqualValues(t, runs, closed.Load()) })
	}
	wg.Wait()
}

func TestToolAssemblyRespectsCatalogBeforeGuidance(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	assembler := mockassembly.NewMockToolAssembler(t)
	options := mockcomponent.NewMockAgentOptions(t)
	options.EXPECT().FindingTrafficBindingEnabled().Return(true).Once()
	base := []actool.CoreTool{actool.Build(actool.Spec{Name: "report_finding"})}
	assembler.EXPECT().Augment(ctx, "planner").Return(nil, agent.DeferredInfo{}, nil).Once()
	assembler.EXPECT().Resolve(ctx, "planner", base).Return(nil).Once()
	var planner agent.Planner
	planner.SetAgentOptions(options)
	planner.SetToolAssembler(assembler)
	out, def, cleanup := planner.AugmentTools(ctx, "planner", base)
	defer cleanup()
	require.Empty(t, out)
	require.Empty(t, def.FindingGuidance)
}
