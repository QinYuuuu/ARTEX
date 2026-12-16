package skills

import (
	"os"
	"path/filepath"
	"testing"
)

func putSnapshot(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

const snapshotDoc = "---\nname: example\ndescription: Format a local document\n---\n"

func TestValidateTree(t *testing.T) {
	root := t.TempDir()
	putSnapshot(t, filepath.Join(root, "example", "SKILL.md"), snapshotDoc+"Read a document.\n")
	if err := ValidateTree(root); err != nil {
		t.Fatal(err)
	}
	putSnapshot(t, filepath.Join(root, "legacy", "SKILL.md"), "---\n\n## name: legacy\ndescription: Historical skill format\n\n# Read a document\n")
	if err := ValidateTree(root); err != nil {
		t.Fatalf("legacy skill rejected: %v", err)
	}
	if err := os.Symlink("/tmp", filepath.Join(root, "example", "link")); err != nil {
		t.Fatal(err)
	}
	if ValidateTree(root) == nil {
		t.Fatal("accepted symlink")
	}
	if ValidateTree(t.TempDir()) == nil {
		t.Fatal("accepted empty repository")
	}
}
