package gitclient

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
)

type client struct{}

var _ Client = (*client)(nil)

// NewClient returns an HTTP(S) Git command client. It does not access the network.
func NewClient() Client { return &client{} }

func (c *client) ValidateRemoteURL(raw string) error {
	_, err := parseRemoteURL(raw)
	return err
}

func parseRemoteURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(raw, "\r\n\t \x00") {
		return nil, errors.New("skill_git_source.url 必须是 HTTP(S) 仓库地址，不得包含查询参数或片段")
	}
	if u.User != nil {
		password, ok := u.User.Password()
		if !ok || u.User.Username() == "" || password == "" || strings.ContainsAny(u.User.Username(), ":\r\n\x00") || strings.ContainsAny(password, "\r\n\x00") {
			return nil, errors.New("skill_git_source.url 内嵌凭据必须使用有效的 username:token 格式")
		}
	}
	return u, nil
}

type limitedBuffer struct{ bytes.Buffer }

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 8<<20 {
		return 0, errors.New("git output too large")
	}
	return b.Buffer.Write(p)
}

func (c *client) Run(ctx context.Context, remoteURL, tokenEnv, dir string, args ...string) (string, error) {
	if len(args) == 0 {
		return "", errors.New("git command is required")
	}
	u, err := parseRemoteURL(remoteURL)
	if err != nil {
		return "", err
	}
	var authorization string
	if u.User != nil {
		password, _ := u.User.Password()
		authorization = "Basic " + base64.StdEncoding.EncodeToString([]byte(u.User.Username()+":"+password))
	} else if tokenEnv != "" {
		token := os.Getenv(tokenEnv)
		if token == "" || strings.ContainsAny(token, "\r\n\x00") {
			return "", errors.New("Skill Git 认证环境变量未设置或无效")
		}
		authorization = "Bearer " + token
	}
	u.User = nil
	cleanURL := u.String()
	// Pass only the credential-free URL to Git, including clone, which persists
	// its argument as remote.origin.url. Authentication lives in the child env.
	commandArgs := []string{"-c", "core.hooksPath=" + os.DevNull, "-c", "credential.helper=", "-c", "http.followRedirects=false"}
	for _, arg := range args {
		if arg == remoteURL {
			arg = cleanURL
		}
		commandArgs = append(commandArgs, arg)
	}
	cmd := exec.CommandContext(ctx, "git", commandArgs...)
	cmd.Dir = dir
	// Ignore process-level Git overrides, including credential helpers and config
	// injection. No hooks, submodules, shell commands or remote redirects run.
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "GIT_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_ALLOW_PROTOCOL=http:https", "GIT_LFS_SKIP_SMUDGE=1")
	if authorization != "" {
		cmd.Env = append(cmd.Env, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http."+cleanURL+".extraHeader", "GIT_CONFIG_VALUE_0=Authorization: "+authorization)
	}
	var out limitedBuffer
	cmd.Stdout = &out
	// Git diagnostics can contain credentials/URLs. Keep them out of API/logs.
	cmd.Stderr = io.Discard
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("git %s 失败（检查仓库地址、分支、网络及认证）: %w", args[0], err)
	}
	return out.String(), nil
}
