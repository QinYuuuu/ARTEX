package skillsync

import (
	"context"
	"errors"
	"strings"
	"testing"

	mockgit "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/gitclient"
	"github.com/Autumn-27/artex/common/dto"
)

func textPointer(s string) *string { return &s }
func skillChange(base, body string) dto.SkillChangeSet {
	return dto.SkillChangeSet{BaseCommit: base, Message: "Update document formatting", Files: []dto.SkillFileChange{{Path: "example/SKILL.md", Content: textPointer(skillDoc + body + "\n")}}}
}

func TestValidateChanges(t *testing.T) {
	base := strings.Repeat("a", 40)
	for _, p := range []string{"../file", "/absolute", "a/../../file", "a/.git/config", "a/.gitmodules", "README.md", "a\\file", "a/file\n", "a//file", ".git-sync/file", "a/file:stream"} {
		change := skillChange(base, "x")
		change.Files[0].Path = p
		if validateChanges(change) == nil {
			t.Errorf("accepted path %q", p)
		}
	}
	change := skillChange(base, "x")
	change.Files = append(change.Files, change.Files[0])
	if validateChanges(change) == nil {
		t.Fatal("duplicate paths accepted")
	}
	change = skillChange(base, "x")
	change.Files[0].Delete = true
	if validateChanges(change) == nil {
		t.Fatal("delete with content accepted")
	}
	change.Files[0].Content = nil
	if err := validateChanges(change); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c := dto.SkillGitSource{URL: "https://example.invalid/repo.git", Branch: "main", IntervalSeconds: 60, PushEnabled: true}
	client := mockgit.NewMockClient(t)
	client.EXPECT().ValidateRemoteURL(c.URL).Return(nil).Once()
	s, err := newService(t.TempDir(), func() (dto.SkillGitSource, error) { return c, nil }, client)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PushChanges(ctx, skillChange(base, "x")); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel=%v", err)
	}
}
