package skillsync

import (
	"errors"
	"regexp"
	"strings"

	"github.com/Autumn-27/artex/builder/gitclient"
	"github.com/Autumn-27/artex/common/dto"
)

var (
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
