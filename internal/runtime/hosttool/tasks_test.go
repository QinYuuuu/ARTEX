package hosttool

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

type spawnActions struct {
	TaskActions
	launch func(context.Context, dto.TaskSpawn) (string, error)
}

func (a spawnActions) Launch(ctx context.Context, in dto.TaskSpawn) (string, error) {
	return a.launch(ctx, in)
}

func TestSpawnTaskDecodesToolInputs(t *testing.T) {
	for _, profile := range []string{"9", `"9"`} {
		t.Run(profile, func(t *testing.T) {
			input := json.RawMessage(`{"description":"child","goal":"goal","parent_ref":"3","source_task_ids":["02"],"llm_profile_id":` + profile + `,"timeout_seconds":-1,"plan_heartbeat_seconds":15,"seed_first_intent":true}`)
			tools := Tasks{Actions: spawnActions{launch: func(ctx context.Context, in dto.TaskSpawn) (string, error) {
				require.Equal(t, dto.TaskSpawn{
					Description: "child", Goal: "goal", ParentRef: "3", SourceTaskIDs: []string{"02"},
					LLMProfileID: 9, TimeoutSeconds: -1, PlanHeartbeatSeconds: 15, SeedFirstIntent: true,
				}, in)
				return "7", nil
			}}}
			result, err := tools.toolSpawnTask().Call(t.Context(), input, nil)
			require.NoError(t, err)
			require.False(t, result.IsError)
			raw, err := json.Marshal(result)
			require.NoError(t, err)
			require.Contains(t, string(raw), "task created: 7")
		})
	}
}

func TestSpawnTaskForwardsValidationError(t *testing.T) {
	tools := Tasks{Actions: spawnActions{launch: func(context.Context, dto.TaskSpawn) (string, error) {
		return "", errors.New("invalid input")
	}}}
	result, err := tools.toolSpawnTask().Call(t.Context(), json.RawMessage(`{}`), nil)
	require.NoError(t, err)
	require.True(t, result.IsError)
	raw, err := json.Marshal(result)
	require.NoError(t, err)
	require.Contains(t, string(raw), "invalid input")
}
