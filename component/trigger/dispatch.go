package trigger

import (
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
)

const (
	schedKeyLastFinding    = "last_finding_id"    // watermark: max finding node id fired for
	schedKeyFiredGoals     = "fired_goals"        // JSON array of goal node ids already fired
	schedKeyLastTimeout    = "last_timeout_id"    // watermark: max task id fired for task timeout
	schedKeyLastToolCall   = "last_toolcall_id"   // watermark: max activity id fired for tool call
	schedKeyLastTaskCreate = "last_taskcreate_id" // watermark: max task id fired for task create
)

// Init seeds the watermarks on first run so pre-existing findings/goals don't all
// fire at once — only events created AFTER the scheduler first starts count.
func (s *service) Init() {
	if s.store == nil {
		return
	}
	if s.mustState(schedKeyLastFinding) == "" {
		var maxID int64
		if evs, err := s.store.NewFindingsSince(0); err == nil {
			for _, e := range evs {
				if e.NodeID > maxID {
					maxID = e.NodeID
				}
			}
		}
		_ = s.store.SetSchedState(schedKeyLastFinding, strconv.FormatInt(maxID, 10))
	}
	if s.mustState(schedKeyFiredGoals) == "" {
		set := map[int64]bool{}
		if evs, err := s.store.MetGoals(); err == nil {
			for _, e := range evs {
				set[e.NodeID] = true
			}
		}
		s.saveFiredGoalSet(set)
	}
	if s.mustState(schedKeyLastTimeout) == "" {
		var maxID int64
		if evs, err := s.store.TimedOutTasksSince(0); err == nil {
			for _, e := range evs {
				if e.NodeID > maxID {
					maxID = e.NodeID
				}
			}
		}
		_ = s.store.SetSchedState(schedKeyLastTimeout, strconv.FormatInt(maxID, 10))
	}
	if s.mustState(schedKeyLastToolCall) == "" {
		var maxID int64
		if evs, err := s.store.NewToolCallsSince(0); err == nil {
			for _, e := range evs {
				if e.NodeID > maxID {
					maxID = e.NodeID
				}
			}
		}
		_ = s.store.SetSchedState(schedKeyLastToolCall, strconv.FormatInt(maxID, 10))
	}
	if s.mustState(schedKeyLastTaskCreate) == "" {
		var maxID int64
		if evs, err := s.store.NewTasksSince(0); err == nil {
			for _, e := range evs {
				if e.NodeID > maxID {
					maxID = e.NodeID
				}
			}
		}
		_ = s.store.SetSchedState(schedKeyLastTaskCreate, strconv.FormatInt(maxID, 10))
	}
}

// Tick evaluates every enabled trigger once and submits due events.
func (s *service) Tick() {
	if s.store == nil {
		return
	}
	triggers, err := s.store.ListEnabledTriggers()
	if err != nil {
		return
	}
	if len(triggers) == 0 {
		return
	}
	s.fireIntervals(triggers)
	s.fireFindings(triggers)
	s.fireGoals(triggers)
	s.fireTaskTimeouts(triggers)
	s.fireToolCalls(triggers)
	s.fireTaskCreates(triggers)
}

// fireIntervals fires triggers whose interval has elapsed since last_fire.
func (s *service) fireIntervals(triggers []*db.AgentTrigger) {
	now := time.Now()
	for _, tr := range triggers {
		if tr.IntervalSec <= 0 {
			continue
		}
		due := tr.LastFire == nil || now.Sub(*tr.LastFire) >= time.Duration(tr.IntervalSec)*time.Second
		if !due {
			continue
		}
		_ = s.store.TouchTriggerFire(tr.ID)
		ctx := "\n\n【本次为定时触发】" + now.Format(" 2006-01-02 15:04:05 MST")
		s.Fire(dto.TriggerFire{AgentKey: tr.AgentKey, Title: fmt.Sprintf("定时触发 · %s", now.Format("15:04")), Message: tr.IntervalMessage + ctx})
	}
}

// fireFindings fires on_finding triggers for findings above the persisted
// watermark (monotonic node id → no double-fire across restarts).
func (s *service) fireFindings(triggers []*db.AgentTrigger) {
	var want []*db.AgentTrigger
	for _, tr := range triggers {
		if tr.OnFinding {
			want = append(want, tr)
		}
	}
	last, _ := strconv.ParseInt(s.mustState(schedKeyLastFinding), 10, 64)
	events, err := s.store.NewFindingsSince(last)
	if err != nil || len(events) == 0 {
		return
	}
	// Advance the watermark whether or not any on_finding trigger is active: a
	// finding fires only for triggers live at the moment it appears. Otherwise a
	// trigger enabled later would replay the entire historical backlog at once.
	maxID := last
	for _, e := range events {
		if e.NodeID > maxID {
			maxID = e.NodeID
		}
		if len(want) == 0 {
			continue
		}
		msgCtx := fmt.Sprintf("\n\n【本次由任务发现 finding 触发】\n发现: [%s/%s] %s",
			e.VulnClass, e.Severity, e.Summary)
		for _, tr := range want {
			s.Fire(dto.TriggerFire{AgentKey: tr.AgentKey, Title: fmt.Sprintf("finding 触发 · task#%d", e.TaskID),
				Message: tr.FindingMessage + msgCtx, TaskID: e.TaskID, Mergeable: true, TaskDesc: e.TaskDesc, TaskGoal: e.TaskGoal})
		}
	}
	_ = s.store.SetSchedState(schedKeyLastFinding, strconv.FormatInt(maxID, 10))
}

// fireGoals fires on_goal_met triggers for met goals not yet in the fired set.
func (s *service) fireGoals(triggers []*db.AgentTrigger) {
	var want []*db.AgentTrigger
	for _, tr := range triggers {
		if tr.OnGoalMet {
			want = append(want, tr)
		}
	}
	events, err := s.store.MetGoals()
	if err != nil || len(events) == 0 {
		return
	}
	// Mark goals as consumed whether or not a trigger is active, so enabling an
	// on_goal_met trigger later doesn't replay every already-met goal.
	fired := s.firedGoalSet()
	changed := false
	for _, e := range events {
		if fired[e.NodeID] {
			continue
		}
		fired[e.NodeID] = true
		changed = true
		if len(want) == 0 {
			continue
		}
		msgCtx := fmt.Sprintf("\n\n【本次由任务完成目标触发】\n达成目标: %s", e.Summary)
		for _, tr := range want {
			s.Fire(dto.TriggerFire{AgentKey: tr.AgentKey, Title: fmt.Sprintf("目标触发 · task#%d", e.TaskID),
				Message: tr.GoalMessage + msgCtx, TaskID: e.TaskID, Mergeable: true, TaskDesc: e.TaskDesc, TaskGoal: e.TaskGoal})
		}
	}
	if changed {
		s.saveFiredGoalSet(fired)
	}
}

// fireTaskTimeouts fires on_task_timeout triggers for tasks that newly reached
// status='timeout' above the persisted watermark (task id → no double-fire).
func (s *service) fireTaskTimeouts(triggers []*db.AgentTrigger) {
	var want []*db.AgentTrigger
	for _, tr := range triggers {
		if tr.OnTaskTimeout {
			want = append(want, tr)
		}
	}
	last, _ := strconv.ParseInt(s.mustState(schedKeyLastTimeout), 10, 64)
	events, err := s.store.TimedOutTasksSince(last)
	if err != nil || len(events) == 0 {
		return
	}
	// Advance the watermark even with no active trigger — see fireFindings.
	maxID := last
	for _, e := range events {
		if e.NodeID > maxID {
			maxID = e.NodeID
		}
		if len(want) == 0 {
			continue
		}
		msgCtx := "\n\n【本次由任务超时触发】"
		for _, tr := range want {
			s.Fire(dto.TriggerFire{AgentKey: tr.AgentKey, Title: fmt.Sprintf("超时触发 · task#%d", e.TaskID),
				Message: tr.TaskTimeoutMessage + msgCtx, TaskID: e.TaskID, Mergeable: true, TaskDesc: e.TaskDesc, TaskGoal: e.TaskGoal})
		}
	}
	_ = s.store.SetSchedState(schedKeyLastTimeout, strconv.FormatInt(maxID, 10))
}

// fireTaskCreates fires on_task_create triggers for tasks newly created above the
// persisted watermark (task id → no double-fire across restarts).
func (s *service) fireTaskCreates(triggers []*db.AgentTrigger) {
	var want []*db.AgentTrigger
	for _, tr := range triggers {
		if tr.OnTaskCreate {
			want = append(want, tr)
		}
	}
	last, _ := strconv.ParseInt(s.mustState(schedKeyLastTaskCreate), 10, 64)
	events, err := s.store.NewTasksSince(last)
	if err != nil || len(events) == 0 {
		return
	}
	// Advance the watermark even with no active trigger — see fireFindings.
	maxID := last
	for _, e := range events {
		if e.NodeID > maxID {
			maxID = e.NodeID
		}
		if len(want) == 0 {
			continue
		}
		msgCtx := "\n\n【本次由任务创建触发】"
		for _, tr := range want {
			s.Fire(dto.TriggerFire{AgentKey: tr.AgentKey, Title: fmt.Sprintf("任务创建触发 · task#%d", e.TaskID),
				Message: tr.TaskCreateMessage + msgCtx, TaskID: e.TaskID, Mergeable: true, TaskDesc: e.TaskDesc, TaskGoal: e.TaskGoal})
		}
	}
	_ = s.store.SetSchedState(schedKeyLastTaskCreate, strconv.FormatInt(maxID, 10))
}

// fireToolCalls fires on_tool_call triggers for tool calls (tool_result rows) above
// the persisted watermark whose tool name is in the trigger's selected set. The fire
// message carries the task id/desc/goal + tool name + (truncated) input & output.
func (s *service) fireToolCalls(triggers []*db.AgentTrigger) {
	var want []*db.AgentTrigger
	for _, tr := range triggers {
		if tr.OnToolCall && len(tr.ToolNames) > 0 {
			want = append(want, tr)
		}
	}
	last, _ := strconv.ParseInt(s.mustState(schedKeyLastToolCall), 10, 64)
	events, err := s.store.NewToolCallsSince(last)
	if err != nil || len(events) == 0 {
		return
	}
	// Advance the watermark even with no active trigger — see fireFindings.
	maxID := last
	for _, e := range events {
		if e.NodeID > maxID {
			maxID = e.NodeID
		}
		if len(want) == 0 {
			continue
		}
		// A failed finding write has no committed finding to report. Keep other
		// tool-error triggers available for user-defined automation.
		if e.ToolIsErr && e.Tool == "report_finding" {
			continue
		}
		errTag := ""
		if e.ToolIsErr {
			errTag = "[error] "
		}
		msgCtx := fmt.Sprintf("\n\n【本次由工具调用触发】\n工具: %s\n入参: %s\n返回: %s%s",
			e.Tool, trunc(e.ToolInput, 1500), errTag, trunc(e.ToolOutput, 1500))
		for _, tr := range want {
			if !containsFold(tr.ToolNames, e.Tool) {
				continue
			}
			s.Fire(dto.TriggerFire{AgentKey: tr.AgentKey, Title: fmt.Sprintf("工具触发 · %s · task#%d", e.Tool, e.TaskID),
				Message: tr.ToolCallMessage + msgCtx, TaskID: e.TaskID, Mergeable: true, TaskDesc: e.TaskDesc, TaskGoal: e.TaskGoal})
		}
	}
	_ = s.store.SetSchedState(schedKeyLastToolCall, strconv.FormatInt(maxID, 10))
}

// containsFold reports whether name is in set (case-insensitive).
func containsFold(set []string, name string) bool {
	for _, s := range set {
		if strings.EqualFold(s, name) {
			return true
		}
	}
	return false
}

// trunc caps s to max runes, appending an ellipsis + original length when cut.
func trunc(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + fmt.Sprintf("…(已截断,共 %d 字)", len(r))
}

func (s *service) mustState(key string) string {
	v, _ := s.store.GetSchedState(key)
	return v
}

func (s *service) firedGoalSet() map[int64]bool {
	out := map[int64]bool{}
	raw := s.mustState(schedKeyFiredGoals)
	if raw == "" {
		return out
	}
	var ids []int64
	if json.Unmarshal([]byte(raw), &ids) == nil {
		for _, id := range ids {
			out[id] = true
		}
	}
	return out
}

func (s *service) saveFiredGoalSet(set map[int64]bool) {
	ids := make([]int64, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	b, _ := json.Marshal(ids)
	if err := s.store.SetSchedState(schedKeyFiredGoals, string(b)); err != nil {
		log.Printf("[scheduler] save fired goals failed: %v", err)
	}
}
