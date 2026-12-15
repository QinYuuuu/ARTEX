package skillsync

import (
	"os"
	"path/filepath"
	"testing"

	mockgit "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/gitclient"
	"github.com/Autumn-27/artex/common/dto"
)

func put(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

const skillDoc = "---\nname: example\ndescription: Format a local document\n---\n"

func TestValidateConfigAndTree(t *testing.T) {
	base := dto.SkillGitSource{URL: "https://example.invalid/skills.git", Branch: "main", IntervalSeconds: 60}
	client := mockgit.NewMockClient(t)
	for _, branch := range []string{"--upload-pack=x", "main..other", "main.lock", "a//b", "a/.hidden"} {
		c := base
		c.Branch = branch
		if validateConfig(c, client) == nil {
			t.Errorf("accepted branch %q", branch)
		}
	}
	root := t.TempDir()
	put(t, filepath.Join(root, "example", "SKILL.md"), skillDoc+"Read a document.\n")
	if err := validateTree(root); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(root, "legacy", "SKILL.md"), "---\n\n## name: legacy\ndescription: Historical skill format\n\n# Read a document\n")
	if err := validateTree(root); err != nil {
		t.Fatalf("legacy skill rejected: %v", err)
	}
	if err := os.Symlink("/tmp", filepath.Join(root, "example", "link")); err != nil {
		t.Fatal(err)
	}
	if validateTree(root) == nil {
		t.Fatal("accepted symlink")
	}
	if validateTree(t.TempDir()) == nil {
		t.Fatal("accepted empty repository")
	}
}
