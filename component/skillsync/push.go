package skillsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	skillfiles "github.com/Autumn-27/artex/builder/file/skills"
	"github.com/Autumn-27/artex/builder/gitclient"
	"github.com/Autumn-27/artex/common/dto"
)

var ErrConflict = errors.New("Skill 仓库分支已变化，请读取最新版本并重新处理改动")

func validateChanges(change dto.SkillChangeSet) error {
	if !gitclient.ValidCommit(change.BaseCommit) {
		return errors.New("base_commit 必须是完整的小写 Git commit")
	}
	if strings.TrimSpace(change.Message) == "" || len(change.Message) > 4096 || strings.ContainsRune(change.Message, 0) {
		return errors.New("message 必须是非空提交说明，最多 4096 字节")
	}
	if len(change.Files) == 0 || len(change.Files) > 100 {
		return errors.New("一次提交必须包含 1–100 个文件")
	}
	seen := map[string]bool{}
	total := 0
	for _, file := range change.Files {
		p := file.Path
		if len(p) > 512 || !utf8.ValidString(p) || strings.ContainsAny(p, `\:*?"<>|`) || strings.IndexFunc(p, unicode.IsControl) >= 0 || path.IsAbs(p) || path.Clean(p) != p {
			return errors.New("技能文件路径必须是仓库内的相对路径")
		}
		parts := strings.Split(p, "/")
		if len(parts) < 2 {
			return errors.New("只允许修改 <skill>/文件，不能修改仓库根文件")
		}
		for _, part := range parts {
			if part == "" || part == "." || part == ".." || strings.EqualFold(part, ".git") || strings.EqualFold(part, ".gitmodules") || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
				return errors.New("技能文件路径包含非法目录或文件名")
			}
		}
		if strings.HasPrefix(parts[0], ".") {
			return errors.New("不能修改隐藏目录")
		}
		if seen[p] {
			return errors.New("一次提交不能重复修改同一个文件")
		}
		seen[p] = true
		if file.Delete {
			if file.Content != nil || file.Executable != nil {
				return errors.New("删除操作不能同时提供 content 或 executable")
			}
		} else {
			if file.Content == nil || !utf8.ValidString(*file.Content) || strings.ContainsRune(*file.Content, 0) {
				return errors.New("文件 content 必须是 UTF-8 文本")
			}
			total += len(*file.Content)
			if len(*file.Content) > 2<<20 || total > 8<<20 {
				return errors.New("单文件修改最多 2 MiB，一次提交最多 8 MiB")
			}
		}
	}
	for p := range seen {
		for parent := path.Dir(p); parent != "."; parent = path.Dir(parent) {
			if seen[parent] {
				return errors.New("修改路径之间存在文件与目录冲突")
			}
		}
	}
	return nil
}

func (s *service) branchHead(ctx context.Context, c dto.SkillGitSource) (string, error) {
	out, err := s.git.Run(ctx, c.URL, c.TokenEnv, "", "ls-remote", "--exit-code", "--heads", c.URL, "refs/heads/"+c.Branch)
	if err != nil {
		return "", err
	}
	fields := strings.Fields(out)
	if len(fields) != 2 || !gitclient.ValidCommit(fields[0]) || fields[1] != "refs/heads/"+c.Branch {
		return "", errors.New("仓库没有返回指定分支的有效版本")
	}
	return fields[0], nil
}

// PushChanges always creates a direct child of BaseCommit. The explicit lease
// makes the remote ref update a compare-and-swap, including when another writer
// rewinds the branch between our check and the push. No caller-controlled ref,
// merge, rebase or unguarded force push is exposed.
func (s *service) PushChanges(ctx context.Context, change dto.SkillChangeSet) (result dto.SkillPushResult, err error) {
	c, err := s.load()
	if err != nil {
		return result, err
	}
	if err = validateConfig(c, s.git); err != nil {
		return result, err
	}
	if !c.PushEnabled || c.URL == "" {
		return result, errors.New("请先配置 skill_git_source.url 并启用 push_enabled")
	}
	if err = validateChanges(change); err != nil {
		return result, err
	}
	release, err := s.state.BeginPush()
	if err != nil {
		return result, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err = ctx.Err(); err != nil {
		return result, err
	}
	result.Branch = c.Branch
	result.BaseCommit = change.BaseCommit
	parent := filepath.Join(s.cacheDir(), "changes")
	if err = os.MkdirAll(parent, 0700); err != nil {
		return result, err
	}
	result.DraftPath, err = os.MkdirTemp(parent, "change-")
	if err != nil {
		return result, err
	}
	// Preserve the input before network I/O so conflicts/offline failures never
	// lose edits. This file contains no Git credentials.
	b, _ := json.MarshalIndent(change, "", "  ")
	if err = os.WriteFile(filepath.Join(result.DraftPath, "request.json"), b, 0600); err != nil {
		return result, err
	}
	defer func() {
		result.Conflict = errors.Is(err, ErrConflict)
		receipt, _ := json.MarshalIndent(result, "", "  ")
		_ = os.WriteFile(filepath.Join(result.DraftPath, "result.json"), receipt, 0600)
	}()
	auth := c
	if c.PushTokenEnv != "" {
		auth.TokenEnv = c.PushTokenEnv
	}
	result.RemoteCommit, err = s.branchHead(ctx, auth)
	if err != nil {
		return result, err
	}
	if result.RemoteCommit != change.BaseCommit {
		return result, ErrConflict
	}
	repo := filepath.Join(result.DraftPath, "repo")
	if _, err = s.git.Run(ctx, auth.URL, auth.TokenEnv, "", "clone", "--depth=1", "--single-branch", "--no-checkout", "--branch", c.Branch, "--", c.URL, repo); err != nil {
		return result, err
	}
	var head string
	head, err = s.git.Run(ctx, auth.URL, auth.TokenEnv, repo, "rev-parse", "HEAD")
	if err != nil {
		return result, err
	}
	if strings.TrimSpace(head) != change.BaseCommit {
		result.RemoteCommit = strings.TrimSpace(head)
		return result, ErrConflict
	}
	var tree string
	tree, err = s.git.Run(ctx, auth.URL, auth.TokenEnv, repo, "ls-tree", "-rz", "HEAD")
	if err != nil {
		return result, err
	}
	for _, entry := range strings.Split(tree, "\x00") {
		if entry != "" && !strings.HasPrefix(entry, "100644 blob ") && !strings.HasPrefix(entry, "100755 blob ") {
			return result, errors.New("Skill 仓库不支持符号链接或子模块")
		}
	}
	if _, err = s.git.Run(ctx, auth.URL, auth.TokenEnv, repo, "checkout", "--detach", "HEAD"); err != nil {
		return result, err
	}
	for _, file := range change.Files {
		if err = applyChange(repo, file); err != nil {
			return result, err
		}
	}
	if err = skillfiles.ValidateTree(repo); err != nil {
		return result, err
	}
	if _, err = s.git.Run(ctx, auth.URL, auth.TokenEnv, repo, "add", "--all"); err != nil {
		return result, err
	}
	var changed string
	changed, err = s.git.Run(ctx, auth.URL, auth.TokenEnv, repo, "diff", "--cached", "--name-only")
	if err != nil {
		return result, err
	}
	if strings.TrimSpace(changed) == "" {
		return result, errors.New("提交没有文件变化")
	}
	if _, err = s.git.Run(ctx, auth.URL, auth.TokenEnv, repo, "-c", "user.name=ARTEX Bot", "-c", "user.email=bot@artex.local", "-c", "commit.gpgsign=false", "commit", "-m", change.Message); err != nil {
		return result, err
	}
	result.Commit, err = s.git.Run(ctx, auth.URL, auth.TokenEnv, repo, "rev-parse", "HEAD")
	if err != nil {
		return result, err
	}
	result.Commit = strings.TrimSpace(result.Commit)
	var commitParent string
	commitParent, err = s.git.Run(ctx, auth.URL, auth.TokenEnv, repo, "rev-parse", "HEAD^")
	if err != nil {
		return result, err
	}
	if strings.TrimSpace(commitParent) != change.BaseCommit {
		return result, errors.New("提交的父版本与 base_commit 不一致")
	}
	var latest dto.SkillGitSource
	latest, err = s.load()
	if err != nil {
		return result, err
	}
	if latest != c {
		return result, errors.New("推送前配置已变化，草稿已保留")
	}
	ref := "refs/heads/" + c.Branch
	_, err = s.git.Run(ctx, auth.URL, auth.TokenEnv, repo, "push", "--porcelain", "--force-with-lease="+ref+":"+change.BaseCommit, c.URL, "HEAD:"+ref)
	if err != nil {
		remote, readErr := s.branchHead(ctx, auth)
		if readErr == nil {
			result.RemoteCommit = remote
			if remote == result.Commit {
				result.Published = true
				return result, nil
			}
			if remote != change.BaseCommit {
				return result, ErrConflict
			}
		}
		return result, fmt.Errorf("推送结果未确认，重试前请核对远端版本；草稿已保留: %w", err)
	}
	result.Published = true
	result.RemoteCommit = result.Commit
	return result, nil
}

func applyChange(root string, change dto.SkillFileChange) error {
	full := filepath.Join(root, filepath.FromSlash(change.Path))
	// Guard each ancestor as well as the leaf; do not follow filesystem links
	// even if an external process altered the isolated draft after checkout.
	for p := full; p != root; p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			return errors.New("不能修改符号链接")
		}
		if err == nil && p == full && !info.Mode().IsRegular() {
			return errors.New("修改目标必须是普通文件")
		}
	}
	if change.Delete {
		return os.Remove(full)
	}
	mode := os.FileMode(0644)
	if info, err := os.Stat(full); err == nil {
		mode = info.Mode().Perm()
	}
	if change.Executable != nil {
		if *change.Executable {
			mode = 0755
		} else {
			mode = 0644
		}
	}
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		return err
	}
	if err := os.WriteFile(full, []byte(*change.Content), mode); err != nil {
		return err
	}
	return os.Chmod(full, mode)
}
