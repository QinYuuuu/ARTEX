package db

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTriggerStoreConfigurationAndState(t *testing.T) {
	d, _ := initTestDB(t)
	s := &triggerStore{db: d.Core}
	input := AgentTrigger{AgentKey: "a", Enabled: true, IntervalSec: 10, OnFinding: true, OnGoalMet: true,
		OnTaskTimeout: true, OnToolCall: true, OnTaskCreate: true, ToolNames: []string{"a'b", "中文"},
		IntervalMessage: "i", FindingMessage: "f", GoalMessage: "g", TaskTimeoutMessage: "timeout",
		ToolCallMessage: "tool", TaskCreateMessage: "new"}
	first, err := s.CreateTrigger(&input)
	require.NoError(t, err)
	require.Zero(t, input.ID)
	require.Positive(t, first.ID)
	input.ID = first.ID
	require.Equal(t, input, *first)
	supplied := time.Now()
	callerTime := supplied
	other, err := s.CreateTrigger(&AgentTrigger{AgentKey: "b", Enabled: true, LastFire: &callerTime})
	require.NoError(t, err)
	require.Nil(t, other.LastFire)
	require.Equal(t, supplied, callerTime)
	require.Equal(t, []string{}, other.ToolNames)
	enabled, err := s.ListEnabledTriggers()
	require.NoError(t, err)
	require.Equal(t, []*AgentTrigger{first, other}, enabled)
	require.NoError(t, s.TouchTriggerFire(first.ID))
	require.NoError(t, s.UpdateTrigger(&AgentTrigger{ID: first.ID, AgentKey: "b", OnTaskCreate: true}))
	rows, err := s.ListTriggersFor("a")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].LastFire)
	require.Equal(t, AgentTrigger{ID: first.ID, AgentKey: "a", OnTaskCreate: true, ToolNames: []string{}, LastFire: rows[0].LastFire}, *rows[0])
	var names string
	require.NoError(t, d.BunDB.DB.QueryRow("SELECT tool_names FROM agent_triggers WHERE id=$1", first.ID).Scan(&names))
	require.Empty(t, names)
	enabled, err = s.ListEnabledTriggers()
	require.NoError(t, err)
	require.Equal(t, []*AgentTrigger{other}, enabled)
	require.Error(t, s.UpdateTrigger(&AgentTrigger{ID: first.ID, GoalMessage: "bad\x00text"}))
	require.Error(t, s.DeleteTriggersForAgent("a\x00"))
	require.NoError(t, s.DeleteTriggersForAgent("a"))
	rows, err = s.ListTriggersFor("a")
	require.NoError(t, err)
	require.Equal(t, []*AgentTrigger{}, rows)
	_, err = d.BunDB.DB.Exec("UPDATE agent_triggers SET tool_names='malformed' WHERE id=$1", other.ID)
	require.NoError(t, err)
	rows, err = s.ListTriggersFor("b")
	require.NoError(t, err)
	require.Equal(t, []*AgentTrigger{other}, rows)
	require.NoError(t, s.DeleteTrigger(other.ID))
	enabled, err = s.ListEnabledTriggers()
	require.NoError(t, err)
	require.Equal(t, []*AgentTrigger{}, enabled)
	v, err := s.GetSchedState("goals")
	require.NoError(t, err)
	require.Empty(t, v)
	require.NoError(t, s.SetSchedState("goals", "[1]"))
	require.NoError(t, s.SetSchedState("goals", "[1,2]"))
	v, err = s.GetSchedState("goals")
	require.NoError(t, err)
	require.Equal(t, "[1,2]", v)
}

func TestTriggerStoreEvents(t *testing.T) {
	d, _ := initTestDB(t)
	s := &triggerStore{db: d.Core}
	tasks := NewTaskStoreWithDB(d)
	live, err := tasks.CreateTaskWithOptions("desc", "goal", TaskCreateOptions{})
	require.NoError(t, err)
	deleted, err := tasks.CreateTaskWithOptions("old", "old", TaskCreateOptions{})
	require.NoError(t, err)
	_, err = d.BunDB.DB.Exec("UPDATE tasks SET status='timeout', deleted_at=CASE WHEN id=$1 THEN now() END", deleted.ID)
	require.NoError(t, err)
	expected := []TaskEvent{{NodeID: live.ID, TaskID: live.ID, TaskDesc: "desc", TaskGoal: "goal", Summary: "goal"}}
	for _, list := range []func(int64) ([]TaskEvent, error){s.TimedOutTasksSince, s.NewTasksSince} {
		events, err := list(0)
		require.NoError(t, err)
		require.Equal(t, expected, events)
		events, err = list(live.ID)
		require.NoError(t, err)
		require.Equal(t, []TaskEvent{}, events)
	}
	_, err = d.BunDB.DB.Exec(`INSERT INTO exploration_nodes(exploration_id,kind,state,payload) VALUES
        ($1,'finding','confirmed','{"summary":"one","vulnclass":"class","severity":"high"}'),
        ($1,'goal','met','{"text":"text","summary":"other"}'),
        ($1,'goal','met','{"summary":"fallback"}'),
        ($1,'goal','open','{}'), ($2,'goal','met','{}'), ($2,'finding','confirmed','{}')`, live.ExplorationID, deleted.ExplorationID)
	require.NoError(t, err)
	findings, err := s.NewFindingsSince(0)
	require.NoError(t, err)
	require.Len(t, findings, 1)
	require.Equal(t, TaskEvent{NodeID: findings[0].NodeID, TaskID: live.ID, TaskDesc: "desc", TaskGoal: "goal",
		Summary: "one", VulnClass: "class", Severity: "high"}, findings[0])
	findings, err = s.NewFindingsSince(findings[0].NodeID)
	require.NoError(t, err)
	require.Equal(t, []TaskEvent{}, findings)
	goals, err := s.MetGoals()
	require.NoError(t, err)
	require.Len(t, goals, 2)
	require.Equal(t, "text", goals[0].Summary)
	require.Equal(t, "fallback", goals[1].Summary)
	_, err = d.BunDB.DB.Exec(`INSERT INTO activity(exploration_id,kind,tool_use_id,tool,detail,is_error) VALUES
        ($1,'tool_use','k','demo','input',false), ($2,'tool_use','k','demo','other',false),
        ($1,'tool_result','k','demo','output',true), ($1,'tool_result','lost','demo',NULL,false),
        ($1,'tool_result','blank','','',false), ($2,'tool_result','k','demo','old',false)`, live.ExplorationID, deleted.ExplorationID)
	require.NoError(t, err)
	calls, err := s.NewToolCallsSince(0)
	require.NoError(t, err)
	require.Len(t, calls, 2)
	require.Equal(t, TaskEvent{NodeID: calls[0].NodeID, TaskID: live.ID, TaskDesc: "desc", TaskGoal: "goal",
		Tool: "demo", ToolInput: "input", ToolOutput: "output", ToolIsErr: true}, calls[0])
	require.Empty(t, calls[1].ToolInput)
	require.Empty(t, calls[1].ToolOutput)
	rest, err := s.NewToolCallsSince(calls[0].NodeID)
	require.NoError(t, err)
	require.Equal(t, calls[1:], rest)
}
