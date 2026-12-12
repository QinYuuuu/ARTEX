package tasks

import (
	"context"
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/tasks"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func mutationRuntime() legacy.Bindings {
	return legacy.Bindings{
		GetFunc:              func(string) *dto.Task { return &dto.Task{ID: "7"} },
		ValidateProfilesFunc: func([]int64) error { return nil },
		TaskExistsFunc:       func(id string) bool { return id == "1" || id == "7" },
		CreateTaskFunc:       func(context.Context, dto.TaskCreate) (dto.Task, error) { return dto.Task{ID: "7"}, nil },
		DeleteTaskFunc: func(context.Context, string, dto.TaskDeleteOptions) (dto.TaskDeleteResult, error) {
			return dto.TaskDeleteResult{Deleted: "7"}, nil
		},
	}
}

func TestCreateValidation(t *testing.T) {
	runtime := mutationRuntime()
	s := &service{runtime: runtime}

	out, err := s.Create(t.Context(), dto.TaskCreate{})
	require.NoError(t, err)
	require.Equal(t, "7", out.ID)

	runtime.ValidateProfilesFunc = func([]int64) error { return errors.New("bad profile") }
	s.runtime = runtime
	_, err = s.Create(t.Context(), dto.TaskCreate{Description: "d"})
	require.EqualError(t, err, "bad profile")
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Invalid, app.Kind)

	runtime.ValidateProfilesFunc = func([]int64) error { return nil }
	s.runtime = runtime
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

	runtime.CreateTaskFunc = func(context.Context, dto.TaskCreate) (dto.Task, error) {
		return dto.Task{}, db.ErrTaskCategoryNotFound
	}
	s.runtime = runtime
	_, err = s.Create(t.Context(), dto.TaskCreate{})
	require.EqualError(t, err, "任务分类不存在或无效")
	runtime.CreateTaskFunc = func(context.Context, dto.TaskCreate) (dto.Task, error) {
		return dto.Task{}, db.ErrTaskCompanyNotFound
	}
	s.runtime = runtime
	_, err = s.Create(t.Context(), dto.TaskCreate{})
	require.EqualError(t, err, "关联企业不存在或无效")
}

func TestCreateNormalizesBeforeForwarding(t *testing.T) {
	var got dto.TaskCreate
	s := &service{runtime: legacy.Bindings{
		GetFunc:              func(string) *dto.Task { return &dto.Task{ID: "7"} },
		ValidateProfilesFunc: func([]int64) error { return nil },
		TaskExistsFunc:       func(string) bool { return true },
		CreateTaskFunc:       func(_ context.Context, in dto.TaskCreate) (dto.Task, error) { got = in; return dto.Task{ID: "7"}, nil },
	}}
	rule := dto.TaskAssetInterceptRuleInput{Kind: "exact_domain", Pattern: "  example.com  "}
	_, err := s.Create(t.Context(), dto.TaskCreate{
		Name: "  n  ", Description: " ", Goal: "g", LLMProfileID: ptr(int64(5)),
		SourceTaskIDs: []string{"007"}, CompanyIDs: []int64{2}, InterceptRules: []dto.TaskAssetInterceptRuleInput{rule},
	})
	require.NoError(t, err)
	require.Equal(t, "未命名任务", got.Description)
	require.Equal(t, "n", got.Name)
	require.Equal(t, []int64{5}, got.LLMProfileIDs)
	require.Equal(t, []string{"7"}, got.SourceTaskIDs)
	require.Equal(t, []int64{2}, got.CompanyIDs)
	require.Equal(t, "block", got.InterceptRules[0].Action)
	require.Equal(t, "example.com", got.InterceptRules[0].Pattern)
}

func TestCategoryValidationAndMapping(t *testing.T) {
	runtime := mutationRuntime()
	s := &service{runtime: runtime}
	_, err := s.UpdateCategory(t.Context(), "7", dto.TaskCategoryPatch{})
	require.EqualError(t, err, "category_id is required")
	_, err = s.UpdateCategory(t.Context(), "7", dto.TaskCategoryPatch{Present: true, CategoryID: ptr(int64(0))})
	require.EqualError(t, err, "任务分类 id 无效")

	for failure, want := range map[error]string{
		db.ErrTaskCategoryInvalid:      db.ErrTaskCategoryInvalid.Error(),
		db.ErrTaskCategoryNameConflict: "分类名称已存在",
		db.ErrTaskCategoryNotFound:     db.ErrTaskCategoryNotFound.Error(),
		db.ErrTaskCategoryTaskNotFound: db.ErrTaskCategoryTaskNotFound.Error(),
	} {
		store := mockdb.NewMockTaskCategoryStore(t)
		store.EXPECT().SetTask(mock.Anything, int64(7), (*int64)(nil)).Return(nil, failure).Once()
		s.categories, s.categoryRuntime = store, &taskruntime.Registry{}
		_, err := s.UpdateCategory(t.Context(), "7", dto.TaskCategoryPatch{Present: true})
		require.EqualError(t, err, want)
	}
}

func TestCategoryBatchItems(t *testing.T) {
	store := mockdb.NewMockTaskCategoryStore(t)
	store.EXPECT().SetTasks(mock.Anything, []int64{7}, (*int64)(nil)).Return([]int64{7}, &db.TaskCategory{ID: 3, Name: "c"}, nil).Once()
	s := &service{runtime: mutationRuntime(), categories: store, categoryRuntime: &taskruntime.Registry{}}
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
