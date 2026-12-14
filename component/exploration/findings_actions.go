package exploration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
)

const (
	maxFindingFollowUpRunes     = 4000
	maxFindingRetestNotesRunes  = 4000
	findingFollowUpAuditSummary = "人工提交漏洞深入利用意图"
)

// findingRetestToolKeys must be enabled and bound to the retester agent before a
// retest can start; the agent itself has no way to record a result otherwise.
var findingRetestToolKeys = []string{"get_finding_retest_context", "record_finding_retest_result"}

// DeepenFinding creates a high-priority human Worker intent under the finding's
// original task. The store write validates and links the live finding node; task
// admission then revives or queues the task through the shared concurrency path.
func (s *service) DeepenFinding(ctx context.Context, in dto.FindingDeepen) (dto.FindingDeepenResult, error) {
	if in.FindingID <= 0 {
		return dto.FindingDeepenResult{}, apperrors.New(apperrors.Invalid, "bad finding id")
	}
	description := strings.TrimSpace(in.Description)
	switch {
	case description == "":
		return dto.FindingDeepenResult{}, apperrors.New(apperrors.Invalid, "description is required")
	case utf8.RuneCountInString(description) > maxFindingFollowUpRunes:
		return dto.FindingDeepenResult{}, apperrors.New(apperrors.Invalid,
			fmt.Sprintf("description must be at most %d characters", maxFindingFollowUpRunes))
	}
	finding, err := s.finding(in.FindingID)
	if err != nil {
		return dto.FindingDeepenResult{}, err
	}
	if finding.TaskID == nil || finding.NodeID == nil {
		return dto.FindingDeepenResult{}, apperrors.New(apperrors.Conflict, "finding origin task or node is no longer available")
	}
	taskID := i64s(*finding.TaskID)
	explorationID, ok := s.registry.ExplorationID(taskID)
	if !ok {
		return dto.FindingDeepenResult{}, apperrors.New(apperrors.Conflict, "finding origin task is no longer available")
	}
	store := s.store(explorationID)
	if store == nil {
		return dto.FindingDeepenResult{}, apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	end, ok := s.registry.BeginOperation(taskID)
	if !ok {
		return dto.FindingDeepenResult{}, apperrors.New(apperrors.Conflict, "task is being deleted")
	}
	defer end()

	audit := db.Activity{Worker: "system", Kind: "text", Summary: findingFollowUpAuditSummary, Detail: description}
	intentID, committed, err := store.AddFindingFollowUpIntent(in.FindingID, *finding.NodeID, description, audit)
	if errors.Is(err, db.ErrFindingOriginUnavailable) {
		return dto.FindingDeepenResult{}, apperrors.New(apperrors.Conflict, "finding origin task or node is no longer available")
	}
	if err != nil {
		return dto.FindingDeepenResult{}, err
	}
	queued, err := s.registry.Admit(taskID, "resume")
	if err != nil {
		// The intent was committed before admission; discard it so a failed
		// admission cannot leave work the task will never own.
		if rollbackErr := s.nodes(explorationID).DiscardOpenIntent(intentID); rollbackErr != nil {
			err = errors.Join(err, fmt.Errorf("discard follow-up intent %d: %w", intentID, rollbackErr))
		}
		return dto.FindingDeepenResult{}, err
	}
	// The audit row committed atomically with the intent. Publish that exact row;
	// emitting another copy would break DB/SSE correspondence.
	if s.activities != nil {
		s.activities.Publish(taskID, committed)
	}
	s.registry.Touch(taskID)
	// Admission can wake a Worker immediately. Report the persisted intent state
	// observed at response time instead of always claiming it is still open. The
	// task-level queued flag remains separate because a queued task intentionally
	// keeps its Worker intent open until it receives a concurrency slot.
	state := "open"
	if current, err := s.nodes(explorationID).GetNode(intentID); err == nil && current != nil {
		state = current.State
	}
	return dto.FindingDeepenResult{TaskID: taskID, IntentID: i64s(intentID), State: state, Queued: queued}, nil
}

// StartFindingRetest starts a retest conversation, or joins the one already
// running for this finding. The finding record itself is never modified here.
func (s *service) StartFindingRetest(ctx context.Context, in dto.FindingRetestStart) (dto.FindingRetestStartResult, error) {
	invalid := func(kind apperrors.Kind, message string) (dto.FindingRetestStartResult, error) {
		return dto.FindingRetestStartResult{}, apperrors.New(kind, message)
	}
	if s.retests == nil {
		return invalid(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	if in.FindingID <= 0 {
		return invalid(apperrors.Invalid, "bad finding id")
	}
	notes := strings.TrimSpace(in.Notes)
	if utf8.RuneCountInString(notes) > maxFindingRetestNotesRunes {
		return invalid(apperrors.Invalid, fmt.Sprintf("复测补充说明最多 %d 个字符", maxFindingRetestNotesRunes))
	}
	finding, err := s.findings.GetFinding(in.FindingID)
	if err != nil {
		return dto.FindingRetestStartResult{}, err
	}
	if finding == nil {
		return invalid(apperrors.NotFound, "finding not found")
	}
	agent, err := s.agents.GetAgentByKey(db.FindingRetestAgentKey)
	if err != nil {
		return dto.FindingRetestStartResult{}, err
	}
	if agent == nil || !agent.Enabled {
		return invalid(apperrors.Conflict, "漏洞复测 Agent 不存在或未启用，请在 Agent 管理中配置 retester")
	}
	for _, key := range findingRetestToolKeys {
		tool, err := s.tools.GetTool(ctx, key)
		if err != nil {
			return dto.FindingRetestStartResult{}, err
		}
		if tool == nil || !tool.Enabled || !slices.Contains(tool.Agents, agent.Key) {
			return invalid(apperrors.Conflict, "请为复测 Agent 启用并绑定工具："+key)
		}
	}
	if s.chat == nil || !s.chat.Available(db.FindingRetestAgentKey) {
		reason := "LLM 未就绪，无法复测"
		if s.chat != nil {
			reason = s.chat.UnavailableReason()
		}
		return invalid(apperrors.Unavailable, reason)
	}
	if s.ctx != nil && s.ctx.Err() != nil {
		return invalid(apperrors.Unavailable, "服务正在停止")
	}
	retest, conversation, created, err := s.retests.CreateFindingRetest(ctx, in.FindingID, notes)
	if errors.Is(err, sql.ErrNoRows) {
		return invalid(apperrors.NotFound, "finding not found")
	}
	if err != nil {
		return dto.FindingRetestStartResult{}, err
	}
	if created && s.conversations != nil {
		s.conversations.StartTurn(conversationDTO(conversation), dto.ConversationTurn{Message: retest.InitialMessage()})
	}
	return dto.FindingRetestStartResult{Retest: dto.FindingRetest(*retest), Created: created}, nil
}

func conversationDTO(c *db.Conversation) dto.Conversation {
	if c == nil {
		return dto.Conversation{}
	}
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
