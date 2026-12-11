package tasktemplate

import (
	"errors"
	"strings"
	"testing"
	"time"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func ptr[T any](v T) *T { return &v }

func TestValidationOrder(t *testing.T) {
	for _, tc := range []struct {
		in      dto.TaskTemplateInput
		message string
	}{
		{dto.TaskTemplateInput{}, "invalid task template: name is required"},
		{dto.TaskTemplateInput{Name: "n"}, "invalid task template: description is required"},
		{dto.TaskTemplateInput{Name: "n", Description: "d"}, "invalid task template: goal is required"},
		{dto.TaskTemplateInput{Name: strings.Repeat("界", 121)}, "name 最多 120 个字符"},
		{dto.TaskTemplateInput{Description: strings.Repeat("界", 16001)}, "description 最多 16000 个字符"},
		{dto.TaskTemplateInput{Goal: strings.Repeat("界", 16001)}, "goal 最多 16000 个字符"},
		{dto.TaskTemplateInput{InterceptRules: []dto.TaskAssetInterceptRuleInput{{Action: "bad"}}}, "拦截/允许规则无效：action 必须是 block 或 allow"},
	} {
		s := &service{store: mocks.NewMockTaskTemplateStore(t)}
		_, err := s.Create(t.Context(), tc.in)
		require.EqualError(t, err, tc.message)
		var app *apperrors.Error
		require.ErrorAs(t, err, &app)
		require.Equal(t, apperrors.Invalid, app.Kind)
	}
	s := &service{store: mocks.NewMockTaskTemplateStore(t)}
	_, err := s.Update(t.Context(), 7, dto.TaskTemplatePatch{})
	require.EqualError(t, err, "至少需要提供 name、description、goal、category_id 或 intercept_rules")
	_, err = s.Update(t.Context(), 7, dto.TaskTemplatePatch{Goal: ptr(" \t")})
	require.EqualError(t, err, "invalid task template: goal is required")
	_, err = s.Update(t.Context(), 7, dto.TaskTemplatePatch{Name: ptr(""), SetInterceptRules: true, InterceptRules: []dto.TaskAssetInterceptRuleInput{{Action: "bad"}}})
	require.EqualError(t, err, "拦截/允许规则无效：action 必须是 block 或 allow")
}

func TestCreateNormalizationAndDTO(t *testing.T) {
	store := mocks.NewMockTaskTemplateStore(t)
	s := &service{store: store}
	rule := dto.TaskAssetInterceptRuleInput{Enabled: true, Kind: "exact_ip", Pattern: " 192.0.2.1 ", Note: " note "}
	rules := []db.TaskInterceptRuleInput{{Enabled: true, Action: "block", Kind: "exact_ip", Pattern: "192.0.2.1", Note: " note "}}
	row := &db.TaskTemplate{ID: 7, Name: "a b", NKey: "private", Description: "d", Goal: "g", CategoryID: ptr(int64(3)), InterceptRules: rules, CreatedAt: time.Unix(100, 0), UpdatedAt: time.Unix(200, 0)}
	store.EXPECT().CreateTaskTemplate(db.TaskTemplateInput{Name: "a b", Description: "d", Goal: "g", CategoryID: ptr(int64(3)), InterceptRules: rules}).Return(row, nil).Once()
	in := dto.TaskTemplateInput{Name: " a" + strings.Repeat(" ", 200) + "b ", Description: " d ", Goal: "\tg\n", CategoryID: ptr(int64(3)), InterceptRules: []dto.TaskAssetInterceptRuleInput{rule}}
	out, err := s.Create(t.Context(), in)
	require.NoError(t, err)
	require.Equal(t, "a b", out.Name)
	require.Equal(t, row.CreatedAt, out.CreatedAt)
	require.Equal(t, row.UpdatedAt, out.UpdatedAt)
	require.Equal(t, "block", out.InterceptRules[0].Action)
	*out.CategoryID = 99
	out.InterceptRules[0].Pattern = "changed"
	require.EqualValues(t, 3, *row.CategoryID)
	require.Equal(t, "192.0.2.1", row.InterceptRules[0].Pattern)
	require.Equal(t, rule, in.InterceptRules[0])
}

func TestPatchOnlySuppliedFields(t *testing.T) {
	store := mocks.NewMockTaskTemplateStore(t)
	s := &service{store: store}
	goal := " changed "
	store.EXPECT().PatchTaskTemplate(int64(7), db.TaskTemplatePatch{Goal: ptr("changed")}).Return(&db.TaskTemplate{ID: 7, Goal: "changed"}, nil).Once()
	out, err := s.Update(t.Context(), 7, dto.TaskTemplatePatch{Goal: &goal, CategoryID: ptr(int64(3)), InterceptRules: []dto.TaskAssetInterceptRuleInput{{Action: "ignored"}}})
	require.NoError(t, err)
	require.Equal(t, "changed", out.Goal)
	require.Equal(t, " changed ", goal)
	require.NotNil(t, out.InterceptRules)
	store.EXPECT().PatchTaskTemplate(int64(7), db.TaskTemplatePatch{SetCategoryID: true, SetInterceptRules: true}).Return(&db.TaskTemplate{ID: 7}, nil).Once()
	_, err = s.Update(t.Context(), 7, dto.TaskTemplatePatch{SetCategoryID: true, SetInterceptRules: true})
	require.NoError(t, err)
	boundary := strings.Repeat("界", 120)
	store.EXPECT().PatchTaskTemplate(int64(7), db.TaskTemplatePatch{Name: &boundary}).Return(&db.TaskTemplate{ID: 7, Name: boundary}, nil).Once()
	_, err = s.Update(t.Context(), 7, dto.TaskTemplatePatch{Name: ptr(" " + boundary + " ")})
	require.NoError(t, err)
}

func TestRuleValidation(t *testing.T) {
	for _, action := range []string{"", "block", "allow"} {
		rules, err := normalizeRules([]dto.TaskAssetInterceptRuleInput{{Enabled: true, Action: action, Kind: "exact_ip", Pattern: " 192.0.2.1 ", Note: " note "}})
		require.NoError(t, err)
		if action == "" {
			action = "block"
		}
		require.Equal(t, action, rules[0].Action)
		require.Equal(t, "192.0.2.1", rules[0].Pattern)
		require.Equal(t, " note ", rules[0].Note)
	}
	_, err := normalizeRules([]dto.TaskAssetInterceptRuleInput{{Kind: "exact_ip", Pattern: "bad"}})
	require.EqualError(t, err, "拦截/允许规则无效：exact_ip 不是有效 IP 地址：bad")
}

func TestListAndDelete(t *testing.T) {
	store := mocks.NewMockTaskTemplateStore(t)
	s := &service{store: store}
	store.EXPECT().ListTaskTemplates().Return([]*db.TaskTemplate{}, nil).Once()
	out, err := s.List(t.Context())
	require.NoError(t, err)
	require.NotNil(t, out)
	require.Empty(t, out)
	store.EXPECT().ListTaskTemplates().Return([]*db.TaskTemplate{{ID: 2}, {ID: 1}}, nil).Once()
	out, err = s.List(t.Context())
	require.NoError(t, err)
	require.EqualValues(t, 2, out[0].ID)
	require.EqualValues(t, 1, out[1].ID)
	store.EXPECT().DeleteTaskTemplate(int64(7)).Return(true, nil).Once()
	require.NoError(t, s.Delete(t.Context(), 7))
	store.EXPECT().DeleteTaskTemplate(int64(7)).Return(false, nil).Once()
	require.EqualError(t, s.Delete(t.Context(), 7), "task template not found")
	failure := errors.New("query failed")
	store.EXPECT().ListTaskTemplates().Return(nil, failure).Once()
	_, err = s.List(t.Context())
	require.ErrorIs(t, err, failure)
	// Delete errors retain their original classification (HTTP 500).
	store.EXPECT().DeleteTaskTemplate(int64(7)).Return(false, db.ErrTaskTemplateInvalid).Once()
	require.ErrorIs(t, s.Delete(t.Context(), 7), db.ErrTaskTemplateInvalid)
}

func TestStoreErrors(t *testing.T) {
	for _, tc := range []struct {
		failure error
		kind    apperrors.Kind
		message string
	}{
		{db.ErrTaskTemplateInvalid, apperrors.Invalid, "invalid task template"},
		{db.ErrTaskTemplateNameConflict, apperrors.Conflict, "模板名称已存在"},
		{db.ErrTaskTemplateNotFound, apperrors.NotFound, "task template not found"},
	} {
		store := mocks.NewMockTaskTemplateStore(t)
		s := &service{store: store}
		store.EXPECT().CreateTaskTemplate(db.TaskTemplateInput{Name: "n", Description: "d", Goal: "g"}).Return(nil, tc.failure).Once()
		store.EXPECT().PatchTaskTemplate(int64(7), db.TaskTemplatePatch{Goal: ptr("g")}).Return(nil, tc.failure).Once()
		_, createErr := s.Create(t.Context(), dto.TaskTemplateInput{Name: "n", Description: "d", Goal: "g"})
		_, patchErr := s.Update(t.Context(), 7, dto.TaskTemplatePatch{Goal: ptr("g")})
		for _, err := range []error{createErr, patchErr} {
			var app *apperrors.Error
			require.ErrorAs(t, err, &app)
			require.Equal(t, tc.kind, app.Kind)
			require.EqualError(t, err, tc.message)
		}
	}
	failure := errors.New("write failed")
	require.ErrorIs(t, classify(failure), failure)
}

func TestUnavailable(t *testing.T) {
	s := &service{}
	_, listErr := s.List(t.Context())
	_, createErr := s.Create(t.Context(), dto.TaskTemplateInput{})
	_, patchErr := s.Update(t.Context(), 7, dto.TaskTemplatePatch{})
	for _, err := range []error{s.Ready(t.Context()), listErr, createErr, patchErr, s.Delete(t.Context(), 7)} {
		var app *apperrors.Error
		require.ErrorAs(t, err, &app)
		require.Equal(t, apperrors.Unavailable, app.Kind)
	}
}
