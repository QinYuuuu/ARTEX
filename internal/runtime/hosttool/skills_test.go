package hosttool

import (
	"encoding/json"
	"os"
	"testing"

	mockfiles "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/file/skills"
	skillfiles "github.com/Autumn-27/artex/builder/file/skills"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/stretchr/testify/require"
)

func TestSkillTools(t *testing.T) {
	svc := mockfiles.NewMockStore(t)
	s := Skills{Files: svc}
	ctx := t.Context()
	in := json.RawMessage(`{"name":"my-skill","description":"does X","instructions":"## do\n1. a"}`)
	create := dto.SkillCreate{Name: "my-skill", Description: "does X", Instructions: "## do\n1. a"}
	svc.EXPECT().Stat(create.Name).Return(os.ErrNotExist).Once()
	svc.EXPECT().Create(create.Name, skillfiles.Encode(create)).Return(nil).Once()
	res, err := s.toolCreateSkill().Call(ctx, in, nil)
	require.NoError(t, err)
	require.False(t, res.IsError)
	require.Contains(t, res.Flatten(), "skill created: my-skill")

	svc.EXPECT().Stat(create.Name).Return(nil).Once()
	for _, tc := range []struct {
		input json.RawMessage
		want  string
	}{
		{in, "skill 已存在: my-skill"},
		{json.RawMessage(`{"name":"Bad Name","description":"does X"}`), "skill 名不合法"},
		{json.RawMessage(`{"name":"my-skill"}`), "description 必填"},
	} {
		res, err = s.toolCreateSkill().Call(ctx, tc.input, nil)
		require.NoError(t, err)
		require.True(t, res.IsError)
		require.Contains(t, res.Flatten(), tc.want)
	}
	create.Instructions = "## my-skill\n\n1. \n2. \n3. \n"
	svc.EXPECT().Stat(create.Name).Return(os.ErrNotExist).Once()
	svc.EXPECT().Create(create.Name, skillfiles.Encode(create)).Return(nil).Once()
	res, err = s.toolCreateSkill().Call(ctx, json.RawMessage(`{"name":"my-skill","description":"does X"}`), nil)
	require.NoError(t, err)
	require.False(t, res.IsError)
}

func TestSkillWriteDelegatesAndKeepsToolMessages(t *testing.T) {
	svc := mockfiles.NewMockStore(t)
	s := Skills{Files: svc}
	ctx := t.Context()
	for _, tc := range []struct {
		file, passed string
		err          error
		want         string
	}{
		{"  ", "SKILL.md", nil, "skill file written: demo/SKILL.md"},
		{" ./file ", "./file", nil, "skill file written: demo/file"},
		{"../escape", "../escape", apperrors.New(apperrors.Invalid, "invalid path"), "非法路径: invalid path"},
	} {
		svc.EXPECT().Stat("demo").Return(nil).Once()
		svc.EXPECT().WriteFile("demo", tc.passed, []byte("new")).Return(tc.err).Once()
		in, _ := json.Marshal(map[string]string{"name": "demo", "file": tc.file, "content": "new"})
		res, err := s.toolUpdateSkillFile().Call(ctx, in, nil)
		require.NoError(t, err)
		require.Equal(t, tc.err != nil, res.IsError)
		require.Contains(t, res.Flatten(), tc.want)
	}
}

func TestSkillWriteRejectsInvalidOrMissingName(t *testing.T) {
	files := mockfiles.NewMockStore(t)
	s := Skills{Files: files}
	files.EXPECT().Stat("demo").Return(os.ErrNotExist).Once()
	for name, want := range map[string]string{"bad/name": "skill 名不合法", "demo": "skill 不存在: demo"} {
		in, _ := json.Marshal(map[string]string{"name": name, "content": "new"})
		result, err := s.toolUpdateSkillFile().Call(t.Context(), in, nil)
		require.NoError(t, err)
		require.True(t, result.IsError)
		require.Contains(t, result.Flatten(), want)
	}
}

func TestManagedSkillBlocksBothLocalWrites(t *testing.T) {
	s := Skills{Files: mockfiles.NewMockStore(t), Sync: &skillSourceStub{status: dto.SkillSyncStatus{Managed: true}}}
	for _, tool := range []actool.CoreTool{s.toolCreateSkill(), s.toolUpdateSkillFile()} {
		result, err := tool.Call(t.Context(), json.RawMessage("{}"), nil)
		require.NoError(t, err)
		require.True(t, result.IsError)
		require.Contains(t, result.Flatten(), "Git 仓库管理")
	}
}
