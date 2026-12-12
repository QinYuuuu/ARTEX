// Package conversation owns chat thread validation and use-case orchestration.
package conversation

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/chatmentions"
	"github.com/Autumn-27/artex/component/internal/llmprofile"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/conversation"
	convruntime "github.com/Autumn-27/artex/internal/runtime/conversation"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
)

const maxTitleRunes = 200
const maxAgentKeyRunes = 120
const maxDeleteBatch = 100

type service struct {
	store    db.ConversationStore
	profiles llmprofile.Reader
	runtime  legacy.Runtime
	turns    *convruntime.State
	sideRuns *sideruntime.State
	mentions component.ChatMentions
	ctx      context.Context
}

func New(cfg *config.Config) (component.Conversation, error) {
	runtime, ctx, err := legacy.Get(cfg)
	if err != nil {
		return nil, fmt.Errorf("create conversation component: %w", err)
	}
	turns, err := convruntime.Lookup(cfg)
	if err != nil {
		return nil, fmt.Errorf("create conversation component: %w", err)
	}
	mentions, err := chatmentions.New(cfg)
	if err != nil {
		return nil, fmt.Errorf("create conversation component: %w", err)
	}
	requests, err := sideruntime.Lookup(cfg)
	if err != nil {
		return nil, fmt.Errorf("create conversation component: %w", err)
	}
	return &service{
		store:    db.NewConversationStore(),
		profiles: db.NewLLMStore(),
		runtime:  runtime,
		turns:    turns,
		sideRuns: requests,
		mentions: mentions,
		ctx:      ctx,
	}, nil
}

func (s *service) Ready(context.Context) error {
	if s.store == nil {
		return apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	return nil
}

func conversation(c *db.Conversation) dto.Conversation {
	return dto.Conversation{
		ID:           c.ID,
		AgentKey:     c.AgentKey,
		Title:        c.Title,
		LLMProfileID: c.LLMProfileID,
		Pinned:       c.Pinned,
		PinnedAt:     c.PinnedAt,
		CreatedAt:    c.CreatedAt,
		UpdatedAt:    c.UpdatedAt,
	}
}

func (s *service) Get(ctx context.Context, id int64) (dto.Conversation, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.Conversation{}, err
	}
	c, err := s.store.GetConversation(id)
	if err != nil {
		return dto.Conversation{}, err
	}
	if c == nil {
		return dto.Conversation{}, apperrors.New(apperrors.NotFound, "conversation not found")
	}
	return conversation(c), nil
}

func (s *service) List(ctx context.Context) ([]dto.ConversationListItem, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	cs, err := s.store.ListConversations()
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(cs))
	for i, c := range cs {
		ids[i] = c.ID
	}
	running := s.turns.Running(ids)
	items := make([]dto.ConversationListItem, 0, len(cs))
	for _, c := range cs {
		items = append(items, dto.ConversationListItem{Conversation: conversation(c), Running: running[c.ID]})
	}
	return items, nil
}

func (s *service) validateProfile(id *int64) error {
	if id != nil && !llmprofile.Ready(s.profiles, *id) {
		return apperrors.New(apperrors.Invalid, "指定的 LLM 配置不存在或未设置 API Key")
	}
	return nil
}

func (s *service) Create(ctx context.Context, in dto.ConversationCreate) (dto.Conversation, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.Conversation{}, err
	}
	in.AgentKey = strings.TrimSpace(in.AgentKey)
	if in.AgentKey == "" {
		return dto.Conversation{}, apperrors.New(apperrors.Invalid, "agent_key 不能为空")
	}
	if utf8.RuneCountInString(in.AgentKey) > maxAgentKeyRunes {
		return dto.Conversation{}, apperrors.New(apperrors.Invalid, fmt.Sprintf("agent_key 最多 %d 个字符", maxAgentKeyRunes))
	}
	a, err := s.store.GetAgentByKey(in.AgentKey)
	if err != nil {
		return dto.Conversation{}, err
	}
	if a == nil {
		return dto.Conversation{}, apperrors.New(apperrors.NotFound, "agent 不存在")
	}
	if err := s.validateProfile(in.LLMProfileID); err != nil {
		return dto.Conversation{}, err
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = "新对话"
	}
	if utf8.RuneCountInString(title) > maxTitleRunes {
		return dto.Conversation{}, apperrors.New(apperrors.Invalid, fmt.Sprintf("标题最多 %d 个字符", maxTitleRunes))
	}
	c, err := s.store.CreateConversation(in.AgentKey, title, in.LLMProfileID)
	if err != nil {
		return dto.Conversation{}, err
	}
	return conversation(c), nil
}

func (s *service) Rename(ctx context.Context, c dto.Conversation, in dto.ConversationPatch) (dto.Conversation, error) {
	if in.Title == nil && in.Pinned == nil {
		return dto.Conversation{}, apperrors.New(apperrors.Invalid, "至少需要提供 title 或 pinned")
	}
	if in.Title != nil {
		title := strings.TrimSpace(*in.Title)
		if title == "" {
			return dto.Conversation{}, apperrors.New(apperrors.Invalid, "标题不能为空")
		}
		if utf8.RuneCountInString(title) > maxTitleRunes {
			return dto.Conversation{}, apperrors.New(apperrors.Invalid, fmt.Sprintf("标题最多 %d 个字符", maxTitleRunes))
		}
		in.Title = &title
	}
	updated, err := s.store.UpdateConversation(c.ID, db.ConversationPatch{Title: in.Title, Pinned: in.Pinned})
	if err != nil {
		return dto.Conversation{}, err
	}
	if updated == nil {
		return dto.Conversation{}, apperrors.New(apperrors.NotFound, "conversation not found")
	}
	return conversation(updated), nil
}

func (s *service) UpdateProfile(ctx context.Context, c dto.Conversation, id *int64) error {
	if err := s.validateProfile(id); err != nil {
		return err
	}
	return s.store.UpdateConversationProfile(c.ID, id)
}

func (s *service) Delete(ctx context.Context, c dto.Conversation) error {
	s.turns.Cancel(c.ID, apperrors.AbortChatStoppedByUser)
	s.cancelSide(c.ID)
	return s.store.DeleteConversation(c.ID)
}

func (s *service) cancelSide(id int64) {
	if s.sideRuns != nil {
		s.sideRuns.CancelWhere(func(p dto.SideQuestionParent) bool { return p.ConversationID == id })
	}
}

func (s *service) DeleteBatch(ctx context.Context, in []int64) ([]dto.ConversationDeleteItem, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(in))
	seen := make(map[int64]bool, len(in))
	for _, id := range in {
		if id <= 0 {
			return nil, apperrors.New(apperrors.Invalid, "对话 id 无效")
		}
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	if len(ids) == 0 || len(ids) > maxDeleteBatch {
		return nil, apperrors.New(apperrors.Invalid, fmt.Sprintf("ids 数量必须为 1-%d", maxDeleteBatch))
	}
	for _, id := range ids {
		s.turns.Cancel(id, apperrors.AbortChatStoppedByUser)
		s.cancelSide(id)
	}
	deleted, err := s.store.DeleteConversations(ids)
	if err != nil {
		return nil, err
	}
	found := make(map[int64]bool, len(deleted))
	for _, id := range deleted {
		found[id] = true
	}
	items := make([]dto.ConversationDeleteItem, 0, len(ids))
	for _, id := range ids {
		item := dto.ConversationDeleteItem{ID: id, OK: found[id]}
		if !item.OK {
			item.Error = "conversation not found"
		}
		items = append(items, item)
	}
	return items, nil
}

func (s *service) Messages(ctx context.Context, c dto.Conversation, q dto.ConversationMessageQuery) (dto.ConversationMessages, error) {
	out := dto.ConversationMessages{Running: s.turns.Running([]int64{c.ID})[c.ID]}
	var items []db.Activity
	var err error
	if q.Since != nil {
		items, out.Cursor, err = s.store.ConvActivityList(c.ID, *q.Since, max(q.Limit, 1000))
	} else {
		items, out.HasMore, err = s.store.ConvActivityPage(c.ID, q.Before, q.Limit)
		out.Cursor = q.Before
		if len(items) > 0 {
			out.Cursor = items[len(items)-1].ID
		}
	}
	if err != nil {
		return dto.ConversationMessages{}, err
	}
	out.Items = make([]dto.Activity, 0, len(items))
	for _, a := range items {
		out.Items = append(out.Items, activity(a))
	}
	return out, nil
}

func activity(a db.Activity) dto.Activity {
	d := dto.Activity{
		Seq:              a.ID,
		Worker:           a.Worker,
		TS:               a.CreatedAt.Format(time.RFC3339),
		Kind:             a.Kind,
		Tool:             a.Tool,
		ToolUseID:        a.ToolUseID,
		IsError:          a.IsError,
		Summary:          a.Summary,
		Detail:           a.Detail,
		Metadata:         a.Metadata,
		InputTokens:      a.InputTokens,
		OutputTokens:     a.OutputTokens,
		CacheReadTokens:  a.CacheReadTokens,
		CacheWriteTokens: a.CacheWriteTokens,
		MainSeg:          a.MainSeg,
		Inherited:        a.Inherited,
	}
	if a.NodeID != nil {
		d.IntentID = strconv.FormatInt(*a.NodeID, 10)
	}
	if a.SourceTaskID > 0 {
		d.SourceTaskID = strconv.FormatInt(a.SourceTaskID, 10)
	}
	return d
}

func (s *service) Detail(ctx context.Context, c dto.Conversation, seq int64) (string, error) {
	return s.store.ConvActivityDetail(c.ID, seq)
}

func (s *service) Stop(ctx context.Context, c dto.Conversation) (string, error) {
	if s.turns.Cancel(c.ID, apperrors.AbortChatStoppedByUser) {
		return "stopping", nil
	}
	return "idle", nil
}

func (s *service) Send(ctx context.Context, c dto.Conversation, in dto.ChatInput) error {
	msg := strings.TrimSpace(in.Message)
	if msg == "" && len(in.Attachments) == 0 {
		return apperrors.New(apperrors.Invalid, "消息不能为空")
	}
	// Reference preparation keeps the existing application context; request
	// cancellation must not change the lifetime of a detached conversation turn.
	agentMessage, err := s.mentions.Compose(s.ctx, msg)
	if err != nil {
		return err
	}
	if err := s.runtime.CheckModel(c); err != nil {
		return err
	}
	if !s.turns.Acquire(c.ID) {
		return apperrors.New(apperrors.Conflict, "该会话正在处理上一条消息，请稍候")
	}
	ua := db.Activity{Worker: c.AgentKey, Kind: "user", Summary: firstLine(msg, 200), Detail: msg}
	if len(in.Attachments) > 0 {
		blob, _ := json.Marshal(map[string]any{"text": msg, "attachments": in.Attachments})
		ua.Detail = string(blob)
	}
	// Preserve best-effort persistence and its order before starting the run.
	if _, err := s.store.AppendConvActivity(c.ID, ua); err != nil {
		log.Printf("[conv %d] append user msg failed: %v", c.ID, err)
	}
	if c.Title == "" || c.Title == "新对话" {
		title := firstLine(msg, 40)
		if title == "" {
			title = "附件消息"
		}
		_ = s.store.RenameConversation(c.ID, title)
	}
	_ = s.store.TouchConversation(c.ID)
	s.runtime.Start(c, agentMessage, in.Attachments, msg)
	return nil
}

func firstLine(s string, limit int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	if len([]rune(s)) > limit {
		s = string([]rune(s)[:limit]) + "…"
	}
	return s
}
