package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
)

// safeChatID guards the workspace path segment against traversal.
var safeChatID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// Retained as an alias while conversation and worker inputs migrate.
type chatAttachment = dto.ChatAttachment

func (s *Server) prepareChatUpload(_ context.Context, scope, id string) (dto.ChatUploadTarget, error) {
	var sub string
	switch scope {
	case "task":
		sub = "tasks"
	case "session":
		sub = "sessions"
	case "staging":
		sub = "drafts"
	default:
		return dto.ChatUploadTarget{}, apperrors.New(apperrors.Invalid, "scope 必须是 task / session / staging")
	}
	if !safeChatID.MatchString(id) {
		return dto.ChatUploadTarget{}, apperrors.New(apperrors.Invalid, "非法 id")
	}
	target := dto.ChatUploadTarget{Directory: filepath.Join(s.m.dir, sub, id, "uploads")}
	if scope == "task" {
		if s.m.ResolveTask(id) == nil {
			return dto.ChatUploadTarget{}, apperrors.New(apperrors.NotFound, "task not found")
		}
		if !s.engine.beginTaskOperation(id) {
			return dto.ChatUploadTarget{}, apperrors.New(apperrors.Conflict, "任务正在删除，无法上传附件")
		}
		target.TaskKey = id
	}
	if err := os.MkdirAll(target.Directory, 0o755); err != nil {
		s.finishChatUpload(context.Background(), target)
		return dto.ChatUploadTarget{}, fmt.Errorf("建目录失败: %w", err)
	}
	return target, nil
}

func (s *Server) finishChatUpload(_ context.Context, target dto.ChatUploadTarget) {
	if target.TaskKey != "" {
		s.engine.decInflight(target.TaskKey)
	}
}

func (s *Server) saveChatUpload(_ context.Context, target dto.ChatUploadTarget, file dto.ChatUploadFile) (dto.ChatAttachment, error) {
	dest := uniqueUploadPath(target.Directory, file.Name)
	src, err := os.Open(file.TempPath)
	if err != nil {
		return dto.ChatAttachment{}, err
	}
	defer src.Close()
	out, err := os.Create(dest)
	if err != nil {
		return dto.ChatAttachment{}, err
	}
	defer out.Close()
	if _, err := io.Copy(out, src); err != nil {
		return dto.ChatAttachment{}, err
	}
	base := filepath.Base(dest)
	return dto.ChatAttachment{Name: base, Path: "uploads/" + base, Size: file.Size, Abs: dest}, nil
}

// uniqueUploadPath returns dir/name, or dir/name-1, dir/name-2… when it already exists,
// so re-uploading the same filename never clobbers a prior attachment.
func uniqueUploadPath(dir, name string) string {
	dest := filepath.Join(dir, name)
	if _, err := os.Stat(dest); os.IsNotExist(err) {
		return dest
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 1; ; i++ {
		cand := filepath.Join(dir, fmt.Sprintf("%s-%d%s", stem, i, ext))
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			return cand
		}
	}
}

// composeAgentMessage appends an attachment manifest to the user's message so the agent
// knows which files were uploaded and where to Read them. baseDir is the agent's working
// dir (its CWD); we emit ABSOLUTE paths (baseDir + relative) so the agent can Read/Bash
// them unambiguously regardless of how it interprets relative paths.
func composeAgentMessage(msg string, atts []chatAttachment, baseDir string) string {
	if len(atts) == 0 {
		return msg
	}
	var b strings.Builder
	b.WriteString(msg)
	b.WriteString("\n\n【用户上传的附件】(绝对路径，需要时用 Read/Bash 查看)：")
	for _, a := range atts {
		fmt.Fprintf(&b, "\n- %s（%s）", filepath.Join(baseDir, a.Path), humanBytes(a.Size))
	}
	return b.String()
}

// userActivityWithAttachments builds the persisted 'user' activity. With attachments,
// Detail holds JSON {text, attachments} so the transcript renders text + attachment
// cards; Summary stays the plain text (the list payload omits Detail, lazy-loaded).
func userActivityWithAttachments(worker, text string, atts []chatAttachment) db.Activity {
	a := db.Activity{Worker: worker, Kind: "user", Summary: text}
	if len(atts) > 0 {
		blob, _ := json.Marshal(map[string]any{"text": text, "attachments": atts})
		a.Detail = string(blob)
	}
	return a
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
