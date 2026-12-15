package tasks

import (
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestCreateValidation(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().CreateTaskWithOptions("未命名任务", "", db.TaskCreateOptions{}).Return(&db.Task{ID: 7}, nil).Once()
	expectCreation(t, registry, "", false, createdTaskForTest(t, taskruntime.TaskSnapshot{Info: dto.TaskInfo{ID: "7"}}))
	s := &service{registry: registry, tasks: store}

	out, err := s.Create(t.Context(), dto.TaskCreate{})
	require.NoError(t, err)
	require.Equal(t, "7", out.ID)

	// The explicit chain takes precedence over the legacy ID and is checked before sources.
	profiles := mockdb.NewMockLLMStore(t)
	profiles.EXPECT().ProfileByID(int64(9)).Return(nil, nil).Once()
	s.profiles = profiles
	legacyProfileID := int64(5)
	_, err = s.Create(t.Context(), dto.TaskCreate{
		LLMProfileID: &legacyProfileID, LLMProfileIDs: []int64{9}, SourceTaskIDs: []string{"bad"},
	})
	require.EqualError(t, err, "LLM 配置 #9 不存在或未设置 API Key")
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Invalid, app.Kind)

	registry.EXPECT().Exists("1").Return(true).Once()
	registry.EXPECT().Exists("2").Return(false).Once()
	for _, tc := range []struct {
		name string
		in   dto.TaskCreate
		want string
	}{
		{"bad source", dto.TaskCreate{SourceTaskIDs: []string{"x"}}, "关联任务 id 无效或重复"},
		{"duplicate source", dto.TaskCreate{SourceTaskIDs: []string{"1", "01"}}, "关联任务 id 无效或重复"},
		{"missing source", dto.TaskCreate{SourceTaskIDs: []string{"2"}}, "关联任务 #2 不存在"},
		{"bad rule", dto.TaskCreate{InterceptRules: []dto.TaskAssetInterceptRuleInput{{Action: "drop"}}}, "任务级拦截规则无效：action 必须是 block 或 allow"},
	} {
		_, err := s.Create(t.Context(), tc.in)
		require.EqualError(t, err, tc.want, tc.name)
	}

	expectCreation(t, registry, "", false, nil)
	store.EXPECT().CreateTaskWithOptions("未命名任务", "", db.TaskCreateOptions{}).Return(nil, db.ErrTaskCategoryNotFound).Once()
	_, err = s.Create(t.Context(), dto.TaskCreate{})
	require.EqualError(t, err, "任务分类不存在或无效")
	expectCreation(t, registry, "", false, nil)
	store.EXPECT().CreateTaskWithOptions("未命名任务", "", db.TaskCreateOptions{}).Return(nil, db.ErrTaskCompanyNotFound).Once()
	_, err = s.Create(t.Context(), dto.TaskCreate{})
	require.EqualError(t, err, "关联企业不存在或无效")
}

func TestCreateNormalizesBeforeForwarding(t *testing.T) {
	var got db.TaskCreateOptions
	registry := mockruntime.NewMockTaskRegistry(t)
	profiles := mockdb.NewMockLLMStore(t)
	profileID := int64(5)
	mock.InOrder(
		profiles.EXPECT().ProfileByID(profileID).Return(&db.LLMProfile{APIKey: "key"}, nil).Once(),
		registry.EXPECT().Exists("7").Return(true).Once(),
	)
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().CreateTaskWithOptions("未命名任务", "g", mock.Anything).Run(func(_ string, _ string, options db.TaskCreateOptions) { got = options }).Return(&db.Task{ID: 7}, nil).Once()
	expectCreation(t, registry, "", true, createdTaskForTest(t, taskruntime.TaskSnapshot{Info: dto.TaskInfo{ID: "7"}}))
	s := &service{registry: registry, profiles: profiles, tasks: store}
	rule := dto.TaskAssetInterceptRuleInput{Kind: "exact_domain", Pattern: "  example.com  "}
	_, err := s.Create(t.Context(), dto.TaskCreate{
		Name: "  n  ", Description: " ", Goal: "g", LLMProfileID: &profileID,
		SourceTaskIDs: []string{"007"}, CompanyIDs: []int64{2}, InterceptRules: []dto.TaskAssetInterceptRuleInput{rule},
	})
	require.NoError(t, err)
	require.Equal(t, "n", got.Name)
	require.Equal(t, []int64{5}, got.LLMProfileIDs)
	require.Equal(t, []int64{7}, got.SourceTaskIDs)
	require.Equal(t, []int64{2}, got.CompanyIDs)
	require.Equal(t, "block", got.InterceptRules[0].Action)
	require.Equal(t, "example.com", got.InterceptRules[0].Pattern)
}

func TestCategoryValidationAndMapping(t *testing.T) {
	s := &service{registry: registryWithTask(t, "7")}
	_, err := s.UpdateCategory(t.Context(), "7", dto.TaskCategoryPatch{})
	require.EqualError(t, err, "category_id is required")
	invalidCategoryID := int64(0)
	_, err = s.UpdateCategory(t.Context(), "7", dto.TaskCategoryPatch{Present: true, CategoryID: &invalidCategoryID})
	require.EqualError(t, err, "任务分类 id 无效")

	for failure, want := range map[error]string{
		db.ErrTaskCategoryInvalid:      db.ErrTaskCategoryInvalid.Error(),
		db.ErrTaskCategoryNameConflict: "分类名称已存在",
		db.ErrTaskCategoryNotFound:     db.ErrTaskCategoryNotFound.Error(),
		db.ErrTaskCategoryTaskNotFound: db.ErrTaskCategoryTaskNotFound.Error(),
	} {
		store := mockdb.NewMockTaskCategoryStore(t)
		store.EXPECT().SetTask(mock.Anything, int64(7), (*int64)(nil)).Return(nil, failure).Once()
		registry := registryWithTask(t, "7")
		expectCategoryCommit(t, registry, nil, nil, "")
		s.categories, s.registry = store, registry
		_, err := s.UpdateCategory(t.Context(), "7", dto.TaskCategoryPatch{Present: true})
		require.EqualError(t, err, want)
	}
}

func TestCategoryBatchItems(t *testing.T) {
	store := mockdb.NewMockTaskCategoryStore(t)
	store.EXPECT().SetTasks(mock.Anything, []int64{7}, (*int64)(nil)).Return([]int64{7}, &db.TaskCategory{ID: 3, Name: "c"}, nil).Once()
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().Exists("7").Return(true).Once()
	registry.EXPECT().Exists("2").Return(false).Once()
	expectCategoryCommit(t, registry, nil, []string{"7"}, "c")
	s := &service{categories: store, registry: registry}
	_, err := s.UpdateCategoryBatch(t.Context(), dto.TaskCategoryBatchInput{})
	require.EqualError(t, err, "category_id is required")
	_, err = s.UpdateCategoryBatch(t.Context(), dto.TaskCategoryBatchInput{Present: true, TaskIDs: []string{}})
	require.EqualError(t, err, "task_ids 数量必须为 1-100")

	out, err := s.UpdateCategoryBatch(t.Context(), dto.TaskCategoryBatchInput{
		Present: true, TaskIDs: []string{"7", "x", "2", "007"},
	})
	require.NoError(t, err)
	require.Equal(t, []dto.TaskCategoryBatchItem{
		{ID: "7", OK: true},
		{ID: "x", Error: "bad task id"},
		{ID: "2", Error: "task not found"},
	}, out.Items)
	require.Equal(t, int64(3), out.Category.ID)
}

func TestPrepareDeleteCanonicalizes(t *testing.T) {
	s := &service{}
	got, err := s.PrepareDelete(t.Context(), "007")
	require.NoError(t, err)
	require.Equal(t, "7", got)
	for _, raw := range []string{"", "0", "-1", "x", " 7 "} {
		_, err := s.PrepareDelete(t.Context(), raw)
		require.EqualError(t, err, "任务 id 无效")
	}
}
