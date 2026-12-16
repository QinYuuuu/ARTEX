// Package chat constructs the chat component from application configuration.
package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"

	chatfile "github.com/Autumn-27/artex/builder/file/chat"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/chatmentions"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	chatruntime "github.com/Autumn-27/artex/internal/runtime/chat"
	interceptruntime "github.com/Autumn-27/artex/internal/runtime/intercept"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

type service struct {
	files     chatfile.Store
	nodes     db.ExplorationNodeStore
	assets    db.AssetStore
	registry  taskruntime.Registry
	engine    taskruntime.Engine
	state     *chatruntime.State
	execution chatruntime.Execution
	mentions  component.ChatMentions
	workDir   string
}

var _ component.Chat = (*service)(nil)

// New constructs chat stores and borrows the shared chat/task runtimes.
func New(cfg *config.Config, workDir string) (component.Chat, error) {
	registry, scheduler, err := taskruntime.LookupExecution(cfg)
	if err != nil {
		return nil, fmt.Errorf("create chat component: %w", err)
	}
	state, err := chatruntime.Lookup(cfg)
	if err != nil {
		return nil, fmt.Errorf("create chat component: %w", err)
	}
	execution, err := chatruntime.LookupExecution(cfg)
	if err != nil {
		return nil, fmt.Errorf("create chat component: %w", err)
	}
	mentions, err := chatmentions.New(cfg)
	if err != nil {
		return nil, fmt.Errorf("create chat component: %w", err)
	}
	return &service{
		files:     chatfile.New(),
		nodes:     db.NewExplorationNodeStore(),
		assets:    db.NewAssetStore(),
		registry:  registry,
		engine:    scheduler.Engine(),
		state:     state,
		execution: execution,
		mentions:  mentions,
		workDir:   workDir,
	}, nil
}

func (s *service) Status(_ context.Context, key string) (bool, error) {
	task, ok := s.registry.ResolveTask(key)
	if !ok {
		return false, apperrors.New(apperrors.NotFound, "task not found")
	}
	return s.state.Busy(task.TaskID()), nil
}

func (s *service) Stop(_ context.Context, key string) (string, error) {
	task, ok := s.registry.ResolveTask(key)
	if !ok {
		return "", apperrors.New(apperrors.NotFound, "task not found")
	}
	if !s.state.Cancel(task.TaskID(), apperrors.AbortChatStoppedByUser) {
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
		release, ok := s.engine.BeginOperation(id)
		if !ok {
			return dto.ChatUploadTarget{}, apperrors.New(apperrors.Conflict, "任务正在删除，无法上传附件")
		}
		target.TaskKey = id
		target.OperationID = s.state.HoldUpload(release)
	}
	if err := s.files.Mkdir(target.Directory); err != nil {
		s.FinishUpload(ctx, target)
		return dto.ChatUploadTarget{}, fmt.Errorf("建目录失败: %w", err)
	}
	return target, nil
}

func (s *service) FinishUpload(_ context.Context, target dto.ChatUploadTarget) {
	s.state.FinishUpload(target.OperationID)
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

// Send runs one task chat turn. Admission is serialized with deletion's chat
// cancellation: the busy marker is set before the first activity write so a
// concurrent delete either rejects this turn or this turn rejects it.
func (s *service) Send(ctx context.Context, taskID string, in dto.ChatInput) (dto.ChatResult, error) {
	message, err := s.mentions.Compose(ctx, in.Message)
	if err != nil {
		return dto.ChatResult{}, err
	}
	if s.registry.Get(taskID) == nil {
		return dto.ChatResult{}, apperrors.New(apperrors.Conflict, "任务正在删除，无法发送新消息")
	}
	var runCtx context.Context
	var cancel context.CancelCauseFunc
	var finish func()
	err = s.state.WithLock(func(turns *chatruntime.Locked) error {
		if s.registry.IsDeleting(taskID) {
			return apperrors.New(apperrors.Conflict, "任务正在删除，无法发送新消息")
		}
		if turns.Busy(taskID) {
			return apperrors.New(apperrors.Conflict, "主 Agent 正在处理上一条消息，请稍候")
		}
		admittedCtx, release, admitted := s.execution.BeginTurn()
		if !admitted {
			return apperrors.New(apperrors.Unavailable, "server is stopping")
		}
		finish = release
		runCtx, cancel = context.WithCancelCause(admittedCtx)
		runCtx = interceptruntime.WithReviewContext(runCtx, "", dto.InterceptReviewBackground{Source: dto.InterceptBackgroundUserMessage, Text: in.Message})
		turns.Start(taskID, cancel)
		return nil
	})
	if err != nil {
		return dto.ChatResult{}, err
	}
	detached := false
	defer func() {
		if !detached {
			s.state.Finish(taskID, cancel, apperrors.AbortChatTurnFinished)
			finish()
		}
	}()

	// The turn belongs to whichever main-agent segment the user is chatting in.
	// Missing seg (older clients) falls back to the newest segment.
	seg := 0
	if in.Seg != nil && *in.Seg >= 0 {
		seg = *in.Seg
	} else {
		seg = s.execution.MainSegment(taskID)
	}

	s.execution.EmitActivity(taskID, userActivity(in.Message, in.Attachments, seg))
	if sender, ok := s.execution.MainAgent(taskID); ok {
		// The turn can take minutes; run it detached so a page reload or proxy
		// timeout does not cancel it mid-run. Steps stream back via SSE.
		detached = true
		go func() {
			defer finish()
			defer s.state.Finish(taskID, cancel, apperrors.AbortChatTurnFinished)
			if err := sender.Run(runCtx, seg, message, in.Attachments); err != nil && runCtx.Err() == nil {
				s.execution.EmitActivity(taskID, chatruntime.Activity{
					Worker: "mainagent", Kind: "text", IsError: true,
					Summary: "（主 Agent 出错：" + err.Error() + "）", MainSeg: seg,
				})
			}
		}()
		return dto.ChatResult{Accepted: true, Mode: "llm"}, nil
	}
	expID, ok := s.registry.ExplorationID(taskID)
	if !ok {
		return dto.ChatResult{}, apperrors.New(apperrors.Conflict, "任务正在删除，无法发送新消息")
	}
	reply := s.fallbackChat(expID, in.Message)
	s.execution.EmitActivity(taskID, chatruntime.Activity{Worker: "mainagent", Kind: "text", Summary: reply, MainSeg: seg})
	return dto.ChatResult{Reply: reply, Mode: "rule"}, nil
}

// userActivity builds the persisted human turn. With attachments, Detail holds
// JSON {text, attachments} so the transcript renders text plus attachment cards;
// Summary stays the plain text.
func userActivity(text string, attachments []dto.ChatAttachment, seg int) chatruntime.Activity {
	activity := chatruntime.Activity{Worker: "mainagent", Kind: "user", Summary: text, MainSeg: seg}
	if len(attachments) > 0 {
		blob, _ := json.Marshal(map[string]any{"text": text, "attachments": attachments})
		activity.Detail = string(blob)
	}
	return activity
}

func (s *service) SaveUpload(_ context.Context, target dto.ChatUploadTarget, file dto.ChatUploadFile) (dto.ChatAttachment, error) {
	dest, err := s.files.SaveUpload(target.Directory, file.Name, file.TempPath)
	if err != nil {
		return dto.ChatAttachment{}, err
	}
	name := filepath.Base(dest)
	return dto.ChatAttachment{Name: name, Path: "uploads/" + name, Size: file.Size, Abs: dest}, nil
}
