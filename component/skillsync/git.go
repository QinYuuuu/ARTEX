package skillsync

import (
	"bytes"
	"errors"
	"fmt"
	"github.com/Autumn-27/artex/common/dto"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/artex/builder/gitclient"
	"github.com/Autumn-27/norma/skill"
)

var (
	commitPattern = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
	branchPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)
	envPattern    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

func validateConfig(c dto.SkillGitSource, git gitclient.Client) error {
	if c.IntervalSeconds < 60 || c.IntervalSeconds > 86400 {
		return errors.New("skill_git_source.interval_seconds 必须在 60–86400 之间")
	}
	if !branchPattern.MatchString(c.Branch) || strings.Contains(c.Branch, "..") || strings.Contains(c.Branch, "//") || strings.HasSuffix(c.Branch, "/") || strings.HasSuffix(c.Branch, ".") {
		return errors.New("skill_git_source.branch 必须是有效分支名")
	}
	for _, part := range strings.Split(c.Branch, "/") {
		if strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return errors.New("skill_git_source.branch 必须是有效分支名")
		}
	}
	if c.TokenEnv != "" && !envPattern.MatchString(c.TokenEnv) {
		return errors.New("skill_git_source.token_env 必须是环境变量名")
	}
	if c.PushTokenEnv != "" && !envPattern.MatchString(c.PushTokenEnv) {
		return errors.New("skill_git_source.push_token_env 必须是环境变量名")
	}
	if c.URL == "" && !c.Enabled {
		return nil
	}
	return git.ValidateRemoteURL(c.URL)
}

// publicURL is safe for API responses and persisted snapshot provenance. Never
// return the original input on parse failure: it may contain a credential.
func publicURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	u.User = nil
	return u.String()
}

func validateTree(root string) error {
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
