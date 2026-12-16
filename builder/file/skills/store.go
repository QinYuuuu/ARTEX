// Package skills stores skill directories and publishes staged uploads.
package skills

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Autumn-27/artex/builder/zip"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/norma/skill"
)

type Record struct {
	Name, Description, License, Compatibility string
	MCPs, Files                               []string
}
type Store interface {
	WithDirectory(string) Store
	List() ([]Record, error)
	Stat(string) error
	Read(string) ([]byte, error)
	Write(string, []byte) error
	WriteFile(string, string, []byte) error
	Mkdir(string) error
	Remove(string) error
	Files(string) ([]string, error)
	Create(string, []byte) error
	Install(string, string, []zip.Entry, bool) (int, error)
}
type store struct{ skillDir string }

// New captures the resolved skill directory without retaining mutable config.
func New(cfg *config.Config) Store { return &store{skillDir: cfg.SkillDir} }

// WithDirectory returns an independent view for a captured Git snapshot.
// It never changes the configured write directory of the original Store.
func (s *store) WithDirectory(root string) Store { return &store{skillDir: root} }

func (s *store) Stat(p string) error           { _, err := os.Stat(filepath.Join(s.skillDir, p)); return err }
func (s *store) Read(p string) ([]byte, error) { return os.ReadFile(filepath.Join(s.skillDir, p)) }
func (s *store) Write(p string, b []byte) error {
	return os.WriteFile(filepath.Join(s.skillDir, p), b, 0o644)
}

// WriteFile validates the relative path before creating any parent directories.
// Metadata updates use Write directly and never recreate a missing directory.
func (s *store) WriteFile(name, file string, content []byte) error {
	clean, msg := RelativePath(file)
	if msg != "" {
		return apperrors.New(apperrors.Invalid, msg)
	}
	full := filepath.Join(name, clean)
	if err := s.Mkdir(filepath.Dir(full)); err != nil {
		return err
	}
	return s.Write(full, content)
}

func (s *store) Mkdir(p string) error  { return os.MkdirAll(filepath.Join(s.skillDir, p), 0o755) }
func (s *store) Remove(p string) error { return os.RemoveAll(filepath.Join(s.skillDir, p)) }
func (s *store) Files(p string) ([]string, error) {
	return walkSkillFiles(filepath.Join(s.skillDir, p))
}

func (s *store) Create(name string, content []byte) error {
	p := filepath.Join(s.skillDir, name)
	if err := os.MkdirAll(p, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(p, "SKILL.md"), content, 0o644); err != nil {
		_ = os.RemoveAll(p)
		return err
	}
	return nil
}

func (s *store) List() ([]Record, error) {
	root := s.skillDir
	_ = os.MkdirAll(root, 0o755)
	registry, _ := skill.LoadDir(root)
	metadata := map[string]skill.Skill{}
	if registry != nil {
		for _, sk := range registry.List() {
			if sk.Dir != "" {
				metadata[filepath.Base(sk.Dir)] = sk
			}
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	out := []Record{}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		sk := metadata[e.Name()]
		files, _ := walkSkillFiles(filepath.Join(root, e.Name()))
		out = append(out, Record{Name: e.Name(), Description: sk.Description, License: sk.License, Compatibility: sk.Compatibility, MCPs: sk.MCPs, Files: files})
	}
	return out, nil
}

// walkSkillFiles returns all files under root (relative to root), sorted,
// including files in subdirectories (scripts/, references/, assets/, etc.).
// walkSkillFiles returns all entries under root relative to root.
// Directories are included with a trailing "/" so the frontend can distinguish
// them from files and render empty folders in the tree.
func walkSkillFiles(root string) ([]string, error) {
	var entries []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // skip unreadable entries
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil || rel == "." {
			return nil
		}
		if d.IsDir() {
			entries = append(entries, rel+"/")
		} else {
			entries = append(entries, rel)
		}
		return nil
	})
	return entries, err
}

func (s *store) Install(name, prefix string, archive []zip.Entry, overwrite bool) (int, error) {
	rootDir := s.skillDir
	skillPath := filepath.Join(rootDir, name)
	// Extract fully into a temporary directory before publishing. Preserve the
	// existing overwrite order: remove the old directory, then rename the upload.
	_ = os.MkdirAll(rootDir, 0o755)
	tmp, err := os.MkdirTemp(rootDir, ".upload-*")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(tmp) // no-op after a successful rename

	entries, err := zip.Extract(tmp, prefix, archive)
	if err != nil {
		return 0, err
	}
	if _, err := os.Stat(filepath.Join(tmp, "SKILL.md")); err != nil {
		return 0, apperrors.New(apperrors.Invalid, "解压后缺少 SKILL.md")
	}

	if overwrite {
		_ = os.RemoveAll(skillPath)
	}
	if err := os.Rename(tmp, skillPath); err != nil {
		return 0, fmt.Errorf("安装失败：%w", err)
	}

	return entries, nil
}
