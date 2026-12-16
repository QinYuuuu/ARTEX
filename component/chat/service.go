// Package chat constructs the chat component from application configuration.
package chat

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"

	chatfile "github.com/Autumn-27/artex/builder/file/chat"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/chatmentions"
	"github.com/Autumn-27/artex/config"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

type service struct {
	files    chatfile.Store
	registry taskruntime.Registry
	chat     taskruntime.Chat
	mentions component.ChatMentions
	workDir  string
}

var _ component.Chat = (*service)(nil)

// New constructs chat stores and borrows the shared chat/task runtimes.
func New(cfg *config.Config, workDir string) (component.Chat, error) {
	registry, scheduler, err := taskruntime.LookupExecution(cfg)
	if err != nil {
		return nil, fmt.Errorf("create chat component: %w", err)
	}
	mentions, err := chatmentions.New(cfg)
	if err != nil {
		return nil, fmt.Errorf("create chat component: %w", err)
	}
	return &service{
		files:    chatfile.New(),
		registry: registry,
		chat:     scheduler.Engine().Chat(),
		mentions: mentions,
		workDir:  workDir,
	}, nil
}

func (s *service) Status(_ context.Context, key string) (bool, error) {
	task, ok := s.registry.ResolveTask(key)
	if !ok {
		return false, apperrors.New(apperrors.NotFound, "task not found")
	}
	return s.chat.Busy(task.TaskID()), nil
}

func (s *service) Stop(_ context.Context, key string) (string, error) {
	task, ok := s.registry.ResolveTask(key)
	if !ok {
		return "", apperrors.New(apperrors.NotFound, "task not found")
	}
	if !s.chat.Cancel(task.TaskID(), apperrors.AbortChatStoppedByUser) {
		return "idle", nil
	}
	return "stopping", nil
}

var safeChatID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func (s *service) PrepareUpload(ctx context.Context, scope, id string) (dto.ChatUploadTarget, error) {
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
	target := dto.ChatUploadTarget{Directory: filepath.Join(s.workDir, sub, id, "uploads")}
	if scope == "task" {
		if _, ok := s.registry.ResolveTask(id); !ok {
			return dto.ChatUploadTarget{}, apperrors.New(apperrors.NotFound, "task not found")
		}
		token, ok := s.chat.BeginUpload(id)
		if !ok {
			return dto.ChatUploadTarget{}, apperrors.New(apperrors.Conflict, "任务正在删除，无法上传附件")
		}
		target.TaskKey = id
		target.OperationID = token
	}
	if err := s.files.Mkdir(target.Directory); err != nil {
		s.FinishUpload(ctx, target)
		return dto.ChatUploadTarget{}, fmt.Errorf("建目录失败: %w", err)
	}
	return target, nil
}

func (s *service) FinishUpload(_ context.Context, target dto.ChatUploadTarget) {
	s.chat.FinishUpload(target.OperationID)
}

// Prepare captures a canonical task ID before the handler decodes the message.
// Sending still performs its own admission check against concurrent deletion.
func (s *service) Prepare(_ context.Context, key string) (string, error) {
	task, ok := s.registry.ResolveTask(key)
	if !ok {
		return "", apperrors.New(apperrors.NotFound, "no active task")
	}
	id := task.TaskID()
	if s.registry.IsDeleting(id) {
		return "", apperrors.New(apperrors.Conflict, "任务正在删除，无法发送新消息")
	}
	return id, nil
}

// Send prepares the original transcript and expanded model input together.
// Only the runtime decides whether a model is available for this turn.
func (s *service) Send(ctx context.Context, taskID string, in dto.ChatInput) (dto.ChatResult, error) {
	message, err := s.mentions.Compose(ctx, in.Message)
	if err != nil {
		return dto.ChatResult{}, err
	}
	return s.chat.BeginTurn(taskID, dto.ChatSubmission{
		Input: in, AgentMessage: message, Fallback: fallbackCommand(in.Message),
	})
}

func (s *service) SaveUpload(_ context.Context, target dto.ChatUploadTarget, file dto.ChatUploadFile) (dto.ChatAttachment, error) {
	dest, err := s.files.SaveUpload(target.Directory, file.Name, file.TempPath)
	if err != nil {
		return dto.ChatAttachment{}, err
	}
	name := filepath.Base(dest)
	return dto.ChatAttachment{Name: name, Path: "uploads/" + name, Size: file.Size, Abs: dest}, nil
}
