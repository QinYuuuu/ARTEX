package hosttool

import (
	"testing"

	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestSpawnPreservesProfilePrecedence(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		t.Run(map[bool]string{false: "inherited", true: "explicit"}[explicit], func(t *testing.T) {
			registry := mockruntime.NewMockTaskRegistry(t)
			models := mockruntime.NewMockModelRuntime(t)
			spawn := dto.TaskSpawn{
				Goal: "goal", ParentRef: "3", SourceTaskIDs: []string{" 02 "},
				TimeoutSeconds: -1, PlanHeartbeatSeconds: 15, SeedFirstIntent: true,
			}
			profile := int64(4)
			if explicit {
				spawn.LLMProfileID = 9
				models.EXPECT().LoadProfileConfig(spawn.LLMProfileID).Return(dto.ModelConfig{}, true).Once()
				profile = 9
			} else {
				registry.EXPECT().TaskLLMState("3").Return(taskruntime.LLMState{ProfileID: &profile}, true).Once()
			}
			info := dto.TaskInfo{ID: "7", ExplorationID: 70, ParentRef: "3", Description: "未命名任务", Goal: "goal"}
			want := dto.TaskCreateOptions{SourceTaskIDs: []int64{2}, LLMProfileIDs: []int64{profile}, PlanHeartbeatSeconds: 15}
			registry.EXPECT().Exists("2").Return(true).Once()
			registry.EXPECT().CreateAndLaunch(dto.TaskCreation{
				Description: info.Description, Goal: info.Goal, ParentRef: "3", Spawned: true, SeedFirstIntent: true, Options: want,
			}).Return(taskruntime.TaskSnapshot{Info: info}, nil).Once()
			id, err := (taskBinding{registry: registry, models: models}).spawnTask(spawn)
			require.NoError(t, err)
			require.Equal(t, "7", id)
		})
	}
}

func TestSpawnValidatesBeforeCreation(t *testing.T) {
	models := mockruntime.NewMockModelRuntime(t)
	models.EXPECT().LoadProfileConfig(int64(5)).Return(dto.ModelConfig{}, false).Once()
	registry := mockruntime.NewMockTaskRegistry(t)
	binding := taskBinding{registry: registry, models: models}
	in := dto.TaskSpawn{Goal: " ", SourceTaskIDs: []string{"invalid"}, LLMProfileID: 5}
	_, err := binding.spawnTask(in)
	require.EqualError(t, err, "goal 为必填")
	in.Goal = "goal"
	_, err = binding.spawnTask(in)
	require.EqualError(t, err, "关联任务 id 无效或重复")
	in.SourceTaskIDs = nil
	_, err = binding.spawnTask(in)
	require.EqualError(t, err, "LLM 配置 #5 不存在或未设置 API Key")
}
