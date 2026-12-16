package skillsync

import (
	"testing"

	mockgit "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/gitclient"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/require"
)

const skillDoc = "---\nname: example\ndescription: Format a local document\n---\n"

func TestValidateConfig(t *testing.T) {
	base := dto.SkillGitSource{URL: "https://example.invalid/skills.git", Branch: "main", IntervalSeconds: 60}
	client := mockgit.NewMockClient(t)
	for _, branch := range []string{"--upload-pack=x", "main..other", "main.lock", "a//b", "a/.hidden"} {
		c := base
		c.Branch = branch
		if validateConfig(c, client) == nil {
			t.Errorf("accepted branch %q", branch)
		}
	}
}

func TestManualAndScheduledSyncValidateBeforeAdmission(t *testing.T) {
	c := dto.SkillGitSource{Enabled: true, Branch: "main", URL: "https://example.invalid/skills.git", IntervalSeconds: 60}
	git := mockgit.NewMockClient(t)
	state := mockruntime.NewMockSkillRuntime(t)
	s := &service{git: git, state: state, load: func() (dto.SkillGitSource, error) { return c, nil }}
	git.EXPECT().ValidateRemoteURL(c.URL).Return(nil).Times(3)
	state.EXPECT().Begin(c).Return(apperrors.ErrSkillSyncBusy).Once()
	require.ErrorIs(t, s.Start(t.Context()), apperrors.ErrSkillSyncBusy)
	state.EXPECT().Due(c).Return(true).Once()
	state.EXPECT().Begin(c).Return(nil).Once()
	s.Poll(t.Context())
	c.Branch = ".."
	require.Error(t, s.Start(t.Context()))
}
