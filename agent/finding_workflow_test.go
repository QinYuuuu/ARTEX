package agent

import (
	"encoding/json"
	"strings"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/stretchr/testify/require"
)

func TestFindingWorkflowSharedAssemblyAndSwitch(t *testing.T) {
	t.Parallel()
	options := mockcomponent.NewMockAgentOptions(t)
	var chat ChatAgent
	chat.SetAgentOptions(options)
	ts := &ToolSet{worker: "fixture"}
	base := []actool.CoreTool{ts.addFinding(), ts.addHint()}
	for i, tool := range base {
		base[i] = DecorateTool(tool, "CUSTOM DESCRIPTION", tool.InputSchema())
	}
	for _, role := range []string{"worker", "planner", "mainagent", "auto", "pentest", "custom-agent"} {
		for _, on := range []bool{false, true, false} {
			options.EXPECT().FindingTrafficBindingEnabled().Return(on).Once()
			out, def, cleanup := chat.AugmentTools(t.Context(), role, base)
			cleanup()
			system, _ := deferredSystem("USER CUSTOM PROMPT", def)
			if !strings.HasPrefix(system[0], "USER CUSTOM PROMPT") {
				t.Fatal("custom prompt replaced")
			}
			if strings.Contains(system[0], "traffic_refs") != on {
				t.Fatalf("%s: guidance ignored switch: %v", role, on)
			}
			if on && (!strings.Contains(system[0], "TCP") || !strings.Contains(system[0], "evidence_hint_id")) {
				t.Fatal("missing optional/handoff contract")
			}
			for _, tool := range out {
				if !strings.HasPrefix(tool.Description(), "CUSTOM DESCRIPTION") {
					t.Fatal("custom description replaced")
				}
				raw, _ := json.Marshal(tool.InputSchema())
				var schema map[string]any
				require.NoError(t, json.Unmarshal(raw, &schema))
				props := schema["properties"].(map[string]any)
				if (props["traffic_refs"] != nil) != on {
					t.Fatalf("%s: binding schema ignored switch", role)
				}
				if tool.Name() == "add_hint" {
					nested := props["hints"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
					if (nested["traffic_refs"] != nil) != on {
						t.Fatal("nested hint schema ignored switch")
					}
				}
			}
		}
	}
}

func TestToolSetRechecksOptionsAfterAssembly(t *testing.T) {
	t.Parallel()
	options := mockcomponent.NewMockAgentOptions(t)
	var planner Planner
	planner.SetAgentOptions(options)
	tools := planner.newToolSet(nil, "fixture")
	options.EXPECT().FindingTrafficBindingEnabled().Return(true).Once()
	_, def, cleanup := planner.AugmentTools(t.Context(), "planner", []actool.CoreTool{tools.addHint()})
	defer cleanup()
	require.NotEmpty(t, def.FindingGuidance)

	options.EXPECT().FindingTrafficBindingEnabled().Return(false).Once()
	_, err := tools.addOneHint(hintItem{Text: "fixture", TrafficRefs: []dto.TrafficRef{{TrafficID: "fixture"}}})
	require.ErrorContains(t, err, "已关闭")
}
