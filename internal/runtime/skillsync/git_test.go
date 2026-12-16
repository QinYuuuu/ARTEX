package skillsync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	mock_gitclient "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/gitclient"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/builder/gitclient"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/mock"
)

var _ gitclient.Client = (*mock_gitclient.MockClient)(nil)

func TestPushGitFailurePreservesDraftAndUsesWriteToken(t *testing.T) {
	c := dto.SkillGitSource{URL: "https://example.invalid/skills.git", Branch: "main", IntervalSeconds: 60, TokenEnv: "READ_TOKEN", PushTokenEnv: "WRITE_TOKEN", PushEnabled: true}
	client := mock_gitclient.NewMockClient(t)
	client.EXPECT().ValidateRemoteURL(c.URL).Return(nil).Once()
	failure := errors.New("push repository unavailable")
	client.EXPECT().Run(mock.Anything, c.URL, c.PushTokenEnv, "", []string{"ls-remote", "--exit-code", "--heads", c.URL, "refs/heads/main"}).Return("", failure).Once()
	s := testService(t, c, client)
	result, err := s.PushChanges(context.Background(), skillChange(strings.Repeat("a", 40), "Updated skill."))
	if !errors.Is(err, failure) {
		t.Fatalf("lost Git error: %v", err)
	}
	if result.Published || result.Conflict {
		t.Fatal("failed Git read reported as published or conflict")
	}
	for _, name := range []string{"request.json", "result.json"} {
		if _, err := os.Stat(filepath.Join(result.DraftPath, name)); err != nil {
			t.Fatal(err)
		}
	}
}

func testService(t *testing.T, c dto.SkillGitSource, client gitclient.Client) *service {
	state := mockruntime.NewMockSkillRuntime(t)
	state.EXPECT().BeginPush().Return(func() {}, nil).Once()
	return &service{root: t.TempDir(), load: func() (dto.SkillGitSource, error) { return c, nil }, git: client, state: state}
}
