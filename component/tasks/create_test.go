package tasks

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func expectCreation(t *testing.T, registry *mockruntime.MockTaskRegistry, parent string, companies bool, created taskruntime.CreatedTask) *mock.Call {
	t.Helper()
	return registry.EXPECT().CommitCreation(companies, mock.Anything).RunAndReturn(func(_ bool, commit func() (dto.TaskInitialState, error)) (taskruntime.CreatedTask, error) {
		initial, err := commit()
		if err != nil {
			return nil, err
		}
		require.Equal(t, parent, initial.Info.ParentRef)
		require.NotEmpty(t, initial.Info.ID)
		return created, nil
	}).Once()
}

func createdTaskForTest(t *testing.T, snapshot taskruntime.TaskSnapshot) *mockruntime.MockCreatedTask {
	t.Helper()
	created := mockruntime.NewMockCreatedTask(t)
	created.EXPECT().Info().Return(snapshot.Info)
	mock.InOrder(
		created.EXPECT().BeginOperation().Return(func() {}, true).Once(),
		created.EXPECT().Admit("bootstrap").Return(snapshot.Lifecycle.Queued, nil).Once(),
		created.EXPECT().Snapshot().Return(snapshot).Once(),
	)
	return created
}

func TestCreateReleasesBeforeAdmissionAndReadsFinalSnapshot(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	created := mockruntime.NewMockCreatedTask(t)
	nodes := mockdb.NewMockExplorationNodeStore(t)
	store := mockdb.NewMockTaskStore(t)
	s := &service{registry: registry, nodes: nodes, tasks: store}
	first := true
	in := dto.TaskCreate{Description: "description", Goal: "goal", SeedFirstIntent: &first}
	info := dto.TaskInfo{ID: "7", ExplorationID: 70, Description: in.Description, Goal: in.Goal}
	snapshot := taskruntime.TaskSnapshot{Info: info, Lifecycle: taskruntime.LifecycleSnapshot{Queued: true}, Status: "queued"}
	created.EXPECT().Info().Return(info)
	var events []string
	mock.InOrder(
		expectCreation(t, registry, "", false, created),
		store.EXPECT().CreateTaskWithOptions(in.Description, in.Goal, db.TaskCreateOptions{}).Return(&db.Task{ID: 7}, nil).Once(),
		created.EXPECT().BeginOperation().Return(func() { events = append(events, "release") }, true).Once(),
		nodes.EXPECT().AddIntent(info.ExplorationID, mock.Anything, 8, []int64(nil), "seed").Run(func(int64, map[string]any, int, []int64, string) {
			events = append(events, "prepare")
		}).Return(0, errors.New("seed failed")).Once(),
		created.EXPECT().Admit("bootstrap").Run(func(string) { events = append(events, "admit") }).Return(true, nil).Once(),
		created.EXPECT().Snapshot().Return(snapshot).Once(),
	)
	out, err := s.Create(t.Context(), in)
	require.NoError(t, err)
	require.Equal(t, []string{"prepare", "release", "admit"}, events)
	require.True(t, out.Queued)
	require.Equal(t, "queued", out.Status)
}

func TestCreateReturnsCommittedTaskWhenDeleting(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	created := mockruntime.NewMockCreatedTask(t)
	info := dto.TaskInfo{ID: "7"}
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().CreateTaskWithOptions("未命名任务", "", db.TaskCreateOptions{}).Return(&db.Task{ID: 7}, nil).Once()
	expectCreation(t, registry, "", false, created)
	created.EXPECT().Info().Return(info)
	created.EXPECT().BeginOperation().Return(nil, false).Once()
	created.EXPECT().Snapshot().Return(taskruntime.TaskSnapshot{Info: info}).Once()
	first := true
	out, err := (&service{registry: registry, tasks: store}).Create(t.Context(), dto.TaskCreate{SeedFirstIntent: &first})
	require.NoError(t, err)
	require.Equal(t, "7", out.ID)
}

func TestSpawnPreservesProfilePrecedenceAndLaunchOrder(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		t.Run(map[bool]string{false: "inherited", true: "explicit"}[explicit], func(t *testing.T) {
			registry := mockruntime.NewMockTaskRegistry(t)
			created := mockruntime.NewMockCreatedTask(t)
			tasks := mockdb.NewMockTaskStore(t)
			nodes := mockdb.NewMockExplorationNodeStore(t)
			models := mockruntime.NewMockModelRuntime(t)
			s := &service{registry: registry, tasks: tasks, nodes: nodes, providers: models}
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
			want := db.TaskCreateOptions{SourceTaskIDs: []int64{2}, LLMProfileIDs: []int64{profile}, PlanHeartbeatSeconds: 15}
			created.EXPECT().Info().Return(info)
			released := false
			row := &db.Task{ID: 7}
			mock.InOrder(
				registry.EXPECT().Exists("2").Return(true).Once(),
				expectCreation(t, registry, "3", false, created),
				tasks.EXPECT().CreateTaskWithOptions(info.Description, info.Goal, want).Return(row, nil).Once(),
				tasks.EXPECT().SetParentRef(int64(7), "3").Return(errors.New("parent write failed")).Once(),
				created.EXPECT().BeginOperation().Return(func() { released = true }, true).Once(),
				nodes.EXPECT().AddIntent(info.ExplorationID, mock.Anything, 8, []int64(nil), "seed").Return(1, nil).Once(),
				nodes.EXPECT().OriginFactID(info.ExplorationID).Return(0, nil).Once(),
				created.EXPECT().Admit("bootstrap").Run(func(string) { require.True(t, released) }).Return(false, errors.New("admission failed")).Once(),
			)
			id, err := s.Spawn(t.Context(), spawn)
			require.NoError(t, err)
			require.Equal(t, "7", id)
			require.Empty(t, row.ParentRef)
		})
	}
}

func TestSpawnValidatesBeforeCreation(t *testing.T) {
	models := mockruntime.NewMockModelRuntime(t)
	models.EXPECT().LoadProfileConfig(int64(5)).Return(dto.ModelConfig{}, false).Once()
	s := &service{registry: mockruntime.NewMockTaskRegistry(t), providers: models}
	in := dto.TaskSpawn{Goal: " ", SourceTaskIDs: []string{"invalid"}, LLMProfileID: 5}
	_, err := s.Spawn(t.Context(), in)
	require.EqualError(t, err, "goal 为必填")
	in.Goal = "goal"
	_, err = s.Spawn(t.Context(), in)
	require.EqualError(t, err, "关联任务 id 无效或重复")
	in.SourceTaskIDs = nil
	_, err = s.Spawn(t.Context(), in)
	require.EqualError(t, err, "LLM 配置 #5 不存在或未设置 API Key")
}

func TestCreateOptionsPreserveSelectionAndRuleOrder(t *testing.T) {
	in := dto.TaskCreate{
		Name: "child", CategoryID: new(int64(5)),
		SourceTaskIDs: []string{"9", "invalid", "7"}, CompanyIDs: []int64{3, 1},
		LLMProfileIDs: []int64{8, 4}, TimeoutSeconds: 300, PlanHeartbeatSeconds: 600,
		CoverageEnabled: new(false),
		InterceptRules: []dto.TaskAssetInterceptRuleInput{
			{Enabled: true, Action: "block", Kind: "domain", Pattern: "example.com", Note: "first"},
			{Enabled: false, Action: "allow", Kind: "domain", Pattern: "example.org"},
		},
	}
	require.Equal(t, db.TaskCreateOptions{
		Name: "child", CategoryID: new(int64(5)), SourceTaskIDs: []int64{9, 7}, CompanyIDs: []int64{3, 1},
		LLMProfileIDs: []int64{8, 4}, TimeoutSeconds: 300, PlanHeartbeatSeconds: 600, CoverageEnabled: new(false),
		InterceptRules: []db.TaskInterceptRuleInput{
			{Enabled: true, Action: "block", Kind: "domain", Pattern: "example.com", Note: "first"},
			{Enabled: false, Action: "allow", Kind: "domain", Pattern: "example.org"},
		},
	}, createOptions(in))
	require.Equal(t, db.TaskCreateOptions{}, createOptions(dto.TaskCreate{}))
}
