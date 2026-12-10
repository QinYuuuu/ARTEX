package intercept

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"

	llmclient "github.com/Autumn-27/artex/builder/llm/client"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/Autumn-27/artex/internal/interceptruntime"
)

type service struct {
	store  db.InterceptStore
	engine *engine
}

var _ component.Intercept = (*service)(nil)

func New(cfg *config.Config) (component.Intercept, error) {
	pg, err := legacydb.Get(cfg)
	if err != nil {
		return nil, err
	}
	state, err := interceptruntime.Get(cfg)
	if err != nil {
		return nil, err
	}
	models, err := llmclient.NewReviewClient(cfg)
	if err != nil {
		return nil, err
	}
	s := &service{}
	if pg != nil {
		s.store = db.NewInterceptStoreWithDB(pg)
	}
	s.engine = &engine{store: s.store, settings: pg.Settings(), state: state, models: models}
	return s, nil
}
func (s *service) Ready(context.Context) error {
	if s.store == nil {
		return apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	return nil
}
func invalid(message string) error { return apperrors.New(apperrors.Invalid, message) }
func (s *service) ListRules(ctx context.Context) ([]dto.InterceptRule, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	rows, err := s.store.ListInterceptRules()
	if err != nil {
		return nil, err
	}
	out := make([]dto.InterceptRule, 0, len(rows))
	for _, r := range rows {
		out = append(out, dto.InterceptRule(r))
	}
	return out, nil
}
func (s *service) CreateRule(ctx context.Context, in dto.InterceptRuleInput) (dto.InterceptRule, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.InterceptRule{}, err
	}
	if err := validateRule(in); err != nil {
		return dto.InterceptRule{}, invalid(err.Error())
	}
	row, err := s.store.CreateInterceptRule(in.Name, in.MatchTarget, in.MatchType, in.Pattern, in.Action, in.Message, in.Priority, in.Enabled, in.TimeoutEnabled, in.TimeoutSeconds, in.TimeoutAction)
	if err == nil {
		s.engine.Invalidate()
	}
	return dto.InterceptRule(row), err
}
func (s *service) UpdateRule(ctx context.Context, id int64, in dto.InterceptRuleInput) (dto.InterceptRule, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.InterceptRule{}, err
	}
	if err := validateRule(in); err != nil {
		return dto.InterceptRule{}, invalid(err.Error())
	}
	row, err := s.store.UpdateInterceptRule(id, in.Name, in.MatchTarget, in.MatchType, in.Pattern, in.Action, in.Message, in.Priority, in.Enabled, in.TimeoutEnabled, in.TimeoutSeconds, in.TimeoutAction)
	if err == nil {
		s.engine.Invalidate()
	}
	return dto.InterceptRule(row), err
}
func (s *service) DeleteRule(ctx context.Context, id int64) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	if err := s.store.DeleteInterceptRule(id); err != nil {
		return err
	}
	s.engine.Invalidate()
	return nil
}
func (s *service) ToggleRule(ctx context.Context, id int64, enabled bool) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	if err := s.store.ToggleInterceptRule(id, enabled); err != nil {
		return err
	}
	s.engine.Invalidate()
	return nil
}
func (s *service) ListPending(ctx context.Context) ([]dto.InterceptPending, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	rows, err := s.store.ListPendingIntercepts()
	if err != nil {
		return nil, err
	}
	out := make([]dto.InterceptPending, 0, len(rows))
	for _, r := range rows {
		out = append(out, dto.InterceptPending(r))
	}
	return out, nil
}
func (s *service) GetOne(ctx context.Context, id int64) (*dto.InterceptPending, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	row, err := s.store.GetInterceptPending(id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperrors.New(apperrors.NotFound, "not found")
	}
	out := dto.InterceptPending(*row)
	return &out, nil
}
func approval(r db.InterceptApprovalRow) dto.InterceptApprovalRow {
	return dto.InterceptApprovalRow{InterceptPending: dto.InterceptPending(r.InterceptPending), ConvTitle: r.ConvTitle, ConvAgentKey: r.ConvAgentKey, RuleName: r.RuleName}
}
func (s *service) History(ctx context.Context, q dto.InterceptQuery) (dto.InterceptPage, error) {
	out := dto.InterceptPage{Items: []dto.InterceptApprovalRow{}}
	if err := s.Ready(ctx); err != nil {
		return out, err
	}
	switch q.Filter.Status {
	case "", "pending", "allowed", "denied", "timeout":
	default:
		return out, invalid("status 必须是 pending、allowed、denied 或 timeout")
	}
	switch q.Filter.DecisionSource {
	case "", "model", "rule", "unknown":
	default:
		return out, invalid("decision_source 必须是 model、rule 或 unknown")
	}
	var rows []db.InterceptApprovalRow
	var err error
	if q.Paginated || q.Filter != (dto.InterceptApprovalFilter{}) {
		if q.Page < 1 {
			q.Page = 1
		}
		if q.Size < 1 {
			q.Size = 20
		}
		if q.Size > 100 {
			q.Size = 100
		}
		out.Page, out.PageSize = q.Page, q.Size
		if q.TaskID != "" {
			rows, out.Total, err = s.store.ListTaskInterceptsPage(q.TaskID, q.Page, q.Size, db.InterceptApprovalFilter(q.Filter))
		} else {
			rows, out.Total, err = s.store.ListAllInterceptsPage(q.Page, q.Size, db.InterceptApprovalFilter(q.Filter))
		}
	} else {
		if q.TaskID != "" {
			rows, err = s.store.ListTaskIntercepts(q.TaskID)
		} else {
			rows, err = s.store.ListAllIntercepts(200)
		}
		out.Total = len(rows)
	}
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		out.Items = append(out.Items, approval(r))
	}
	return out, nil
}
func (s *service) Detail(ctx context.Context, id int64) (*dto.InterceptDetail, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	row, err := s.store.GetInterceptDetail(id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperrors.New(apperrors.NotFound, "not found")
	}
	out := &dto.InterceptDetail{InterceptApprovalRow: approval(row.InterceptApprovalRow)}
	if row.Audit != nil {
		out.Audit = row.Audit
	}
	return out, nil
}
func (s *service) Execution(ctx context.Context, id, conversation int64) (*dto.InterceptExecution, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	row, err := s.store.GetInterceptExecution(id)
	if errors.Is(err, db.ErrInterceptTaskDeleted) || errors.Is(err, db.ErrInterceptSessionDeleted) {
		return nil, apperrors.New(apperrors.Gone, err.Error())
	}
	if errors.Is(err, db.ErrInterceptExecutionUnavailable) {
		return nil, apperrors.New(apperrors.Conflict, err.Error())
	}
	if err != nil {
		return nil, err
	}
	if row == nil {
		if conversation > 0 {
			exists, err := s.store.ConversationExists(conversation)
			if err != nil {
				return nil, err
			}
			if !exists {
				return nil, apperrors.New(apperrors.Gone, "对话已被删除")
			}
		}
		return nil, apperrors.New(apperrors.NotFound, "审批记录已被删除或不存在")
	}
	out := &dto.InterceptExecution{ConversationID: row.ConversationID, TaskID: row.TaskID, Session: row.Session, Seq: row.Seq, Items: make([]dto.Activity, 0, len(row.Items))}
	for _, a := range row.Items {
		out.Items = append(out.Items, activityDTO(a))
	}
	return out, nil
}
func (s *service) Decide(ctx context.Context, id int64, decision string) error {
	if decision != "allowed" && decision != "denied" {
		return invalid("decision 必须是 allowed 或 denied")
	}
	if err := s.Ready(ctx); err != nil {
		return err
	}
	err := s.engine.Decide(id, decision == "allowed")
	if errors.Is(err, errAlreadyDecided) {
		return apperrors.New(apperrors.Conflict, err.Error())
	}
	return err
}
func (s *service) GetToolConfig(ctx context.Context) ([]string, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	return s.engine.GetEnabledTools()
}
func (s *service) SetToolConfig(ctx context.Context, tools []string) error {
	if tools == nil {
		tools = []string{}
	}
	if err := s.Ready(ctx); err != nil {
		return err
	}
	return s.engine.SetEnabledTools(tools)
}
func (s *service) GetJudgeConfig(ctx context.Context) (dto.InterceptJudgeConfig, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.InterceptJudgeConfig{}, err
	}
	return s.engine.GetJudgeConfig(), nil
}
func (s *service) SetJudgeConfig(ctx context.Context, in dto.InterceptJudgeConfig) error {
	switch in.FailAction {
	case "allow", "ask", "deny":
	default:
		return invalid("fail_action 必须是 allow、ask 或 deny")
	}
	switch in.AskTimeoutAction {
	case "allow", "deny":
	default:
		return invalid("ask_timeout_action 必须是 allow 或 deny")
	}
	if err := s.Ready(ctx); err != nil {
		return err
	}
	return s.engine.SetJudgeConfig(in)
}
func (s *service) JudgeUsage(_ context.Context, days int) (dto.JudgeUsage, error) {
	if s.store == nil {
		return dto.JudgeUsage{Daily: []dto.JudgeDayUsage{}}, nil
	}
	row, err := s.store.JudgeUsageStats(days)
	if err != nil {
		return dto.JudgeUsage{}, err
	}
	out := dto.JudgeUsage{Calls: row.Calls, InputTokens: row.InputTokens, OutputTokens: row.OutputTokens, CacheReadTokens: row.CacheReadTokens, CacheWriteTokens: row.CacheWriteTokens}
	if row.Daily != nil {
		out.Daily = make([]dto.JudgeDayUsage, 0, len(row.Daily))
	}
	for _, day := range row.Daily {
		out.Daily = append(out.Daily, dto.JudgeDayUsage(day))
	}
	return out, nil
}
func validateRule(req dto.InterceptRuleInput) error {
	if req.Name == "" {
		return fmt.Errorf("name 不能为空")
	}
	switch req.MatchTarget {
	case "tool_name", "tool_input":
	default:
		return fmt.Errorf("match_target 必须是 tool_name 或 tool_input")
	}
	switch req.MatchType {
	case "string", "regex":
	default:
		return fmt.Errorf("match_type 必须是 string 或 regex")
	}
	if req.Pattern == "" {
		return fmt.Errorf("pattern 不能为空")
	}
	switch req.Action {
	case "allow", "deny", "ask":
	default:
		return fmt.Errorf("action 必须是 allow、deny 或 ask")
	}
	if req.MatchType == "regex" {
		if _, err := regexp.Compile(req.Pattern); err != nil {
			return fmt.Errorf("pattern 不是有效正则：%w", err)
		}
	}
	return nil
}

func activityDTO(a db.Activity) dto.Activity {
	intent := ""
	if a.NodeID != nil {
		intent = strconv.FormatInt(*a.NodeID, 10)
	}
	d := dto.Activity{
		Seq:              a.ID,
		IntentID:         intent,
		Worker:           a.Worker,
		TS:               a.CreatedAt.Format(time.RFC3339),
		Kind:             a.Kind,
		Tool:             a.Tool,
		ToolUseID:        a.ToolUseID,
		IsError:          a.IsError,
		Summary:          a.Summary,
		Detail:           a.Detail, // list endpoint leaves this empty (lazy)
		Metadata:         a.Metadata,
		InputTokens:      a.InputTokens,
		OutputTokens:     a.OutputTokens,
		CacheReadTokens:  a.CacheReadTokens,
		CacheWriteTokens: a.CacheWriteTokens,
		MainSeg:          a.MainSeg,
	}
	if a.SourceTaskID > 0 {
		d.SourceTaskID = strconv.FormatInt(a.SourceTaskID, 10)
	}
	d.Inherited = a.Inherited
	return d
}

var errAlreadyDecided = errors.New("审批已处理或不存在，请刷新记录")
