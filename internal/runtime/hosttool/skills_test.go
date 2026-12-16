package hosttool

import (
	"encoding/json"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/require"
)

func TestSkillTools(t *testing.T) {
	svc := mockcomponent.NewMockSkill(t)
	s := Skills{Service: svc}
	ctx := t.Context()
	in := json.RawMessage(`{"name":"my-skill","description":"does X","instructions":"## do\n1. a"}`)
	create := dto.SkillCreate{Name: "my-skill", Description: "does X", Instructions: "## do\n1. a"}
	svc.EXPECT().Create(ctx, create).Return(create.Name, nil).Once()
	res, err := s.toolCreateSkill().Call(ctx, in, nil)
	require.NoError(t, err)
	require.False(t, res.IsError)
	require.Contains(t, res.Flatten(), "skill created: my-skill")

	for _, tc := range []struct {
		err  error
		want string
	}{
		{apperrors.ErrSkillExists, "skill 已存在: my-skill"},
		{apperrors.ErrSkillCreateName, "skill 名不合法"},
		{apperrors.ErrSkillDescription, "description 必填"},
		{apperrors.New(apperrors.Conflict, "managed"), "managed"},
	} {
		svc.EXPECT().Create(ctx, create).Return("", tc.err).Once()
		res, err = s.toolCreateSkill().Call(ctx, in, nil)
		require.NoError(t, err)
		require.True(t, res.IsError)
		require.Contains(t, res.Flatten(), tc.want)
	}
	create.Instructions = "## my-skill\n\n1. \n2. \n3. \n"
	svc.EXPECT().Create(ctx, create).Return(create.Name, nil).Once()
	res, err = s.toolCreateSkill().Call(ctx, json.RawMessage(`{"name":"my-skill","description":"does X"}`), nil)
	require.NoError(t, err)
	require.False(t, res.IsError)
}

func TestSkillWriteDelegatesAndKeepsToolMessages(t *testing.T) {
	svc := mockcomponent.NewMockSkill(t)
	s := Skills{Service: svc}
	ctx := t.Context()
	for _, tc := range []struct {
		file, passed string
		err          error
		want         string
	}{
		{"  ", "SKILL.md", nil, "skill file written: demo/SKILL.md"},
		{" ./file ", "./file", nil, "skill file written: demo/file"},
		{"../escape", "../escape", apperrors.New(apperrors.Invalid, "invalid path"), "非法路径: invalid path"},
		{"", "SKILL.md", apperrors.ErrSkillName, "skill 名不合法"},
		{"", "SKILL.md", apperrors.New(apperrors.NotFound, "missing"), "skill 不存在: demo"},
		{"", "SKILL.md", apperrors.New(apperrors.Conflict, "managed"), "managed"},
	} {
		svc.EXPECT().WriteFile(ctx, "demo", tc.passed, "new").Return(tc.err).Once()
		in, _ := json.Marshal(map[string]string{"name": "demo", "file": tc.file, "content": "new"})
		res, err := s.toolUpdateSkillFile().Call(ctx, in, nil)
		require.NoError(t, err)
		require.Equal(t, tc.err != nil, res.IsError)
		require.Contains(t, res.Flatten(), tc.want)
	}
}
