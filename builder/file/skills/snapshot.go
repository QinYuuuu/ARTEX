package skills

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/norma/skill"
)

func ValidateTree(root string) error {
	info, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("Skill 快照必须是普通目录")
	}
	var size int64
	count := 0
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return errors.New("Skill 仓库不支持符号链接")
		}
		if entry.IsDir() {
			if path == filepath.Join(root, ".git") {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("Skill 仓库只能包含普通文件")
		}
		count++
		size += info.Size()
		if info.Size() > 32<<20 || size > 256<<20 || count > 10000 {
			return errors.New("Skill 仓库超出大小限制（单文件 32 MiB，总计 256 MiB，10000 个文件）")
		}
		return nil
	})
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	skillCount := 0
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		path := filepath.Join(root, entry.Name(), "SKILL.md")
		info, err := os.Stat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() > 2<<20 {
			return fmt.Errorf("%s/SKILL.md 无效或超过 2 MiB", entry.Name())
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !utf8.Valid(b) || strings.TrimSpace(string(b)) == "" || bytes.IndexByte(b, 0) >= 0 {
			return fmt.Errorf("%s/SKILL.md 必须是非空 UTF-8 文本", entry.Name())
		}
		skillCount++
	}
	if skillCount == 0 {
		return errors.New("仓库必须至少包含一个 <skill>/SKILL.md")
	}
	// Use the runtime loader's compatibility rules: historical skills may omit
	// frontmatter, in which case the directory name is the skill name. A duplicate
	// name overwrites an entry in Registry; detect that instead of silently hiding
	// a skill. Root Markdown files (README, etc.) are not part of the skill count.
	registry, err := skill.LoadDir(root)
	if err != nil {
		return err
	}
	loaded := 0
	for _, item := range registry.List() {
		if filepath.Dir(item.Dir) == root && !strings.HasPrefix(filepath.Base(item.Dir), ".") {
			loaded++
		}
	}
	if loaded != skillCount {
		return errors.New("Skill 名称重复，无法完整加载仓库")
	}
	return nil
}
