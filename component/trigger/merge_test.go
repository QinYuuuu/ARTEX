package trigger

import (
	"strings"
	"testing"

	triggerruntime "github.com/Autumn-27/artex/internal/runtime/trigger"
)

// A long task goal repeated per event was the dominant bloat. These tests pin the
// fix: the task-context header (description + goal) is rendered ONCE per task, no
// matter how many same-task fires are merged.

const longGoal = "拿到题目 f2-05 的受保护 flag 并通过 submit_flag 提交；本题密文已高度收敛，flag 只能由二进制内嵌数据派生……" // 代表那段几千字的继承事实

func sameTaskFires(n int) []triggerruntime.Run {
	items := make([]triggerruntime.Run, n)
	for i := range items {
		items[i] = triggerruntime.Run{
			AgentKey: "tec_benchmark", TaskID: 72, TaskDesc: "f2-05 逆向", TaskGoal: longGoal,
			Message: "【本次由工具调用触发】\n工具: submit_flag\n入参: {...}\n返回: {correct:false}", Mergeable: true,
		}
	}
	return items
}

func TestMergeAllRunsWritesTaskGoalOnce(t *testing.T) {
	out := mergeAllRuns(sameTaskFires(39))
	if got := strings.Count(out.Message, longGoal); got != 1 {
		t.Fatalf("same-task goal should appear exactly once in a merged-all run, got %d", got)
	}
	if strings.Count(out.Message, "── 触发 ") < 1 || !strings.Contains(out.Message, "触发 39") {
		t.Fatalf("all 39 event bodies should be present: %q", out.Message)
	}
	// A merged run embeds its header inline, so finalTriggerMessage must not re-add it.
	if out.TaskDesc != "" || out.TaskGoal != "" {
		t.Fatalf("merged run must clear taskDesc/taskGoal to avoid a duplicate header")
	}
	if finalTriggerMessage(out) != out.Message {
		t.Fatalf("finalTriggerMessage must not prepend another header for a merged run")
	}
}

func TestMergeAllRunsGroupsInterleavedTasks(t *testing.T) {
	// Fires from two tasks arriving interleaved (A,B,A,B) must still carry each
	// task's context exactly once — grouping, not per-event repetition.
	mk := func(id int64, goal string) triggerruntime.Run {
		return triggerruntime.Run{AgentKey: "a", TaskID: id, TaskDesc: "d", TaskGoal: goal, Message: "body", Mergeable: true}
	}
	out := mergeAllRuns([]triggerruntime.Run{mk(1, "GOAL_A"), mk(2, "GOAL_B"), mk(1, "GOAL_A"), mk(2, "GOAL_B")})
	if got := strings.Count(out.Message, "GOAL_A"); got != 1 {
		t.Fatalf("task #1 goal should appear once despite interleaving, got %d", got)
	}
	if got := strings.Count(out.Message, "GOAL_B"); got != 1 {
		t.Fatalf("task #2 goal should appear once despite interleaving, got %d", got)
	}
	if !strings.Contains(out.Message, "共 2 个任务") {
		t.Fatalf("header should report 2 tasks: %q", out.Message)
	}
	if got := strings.Count(out.Message, "── 触发 "); got != 4 {
		t.Fatalf("all 4 event bodies should be present, got %d", got)
	}
}

func TestMergeTriggeredRunsWritesTaskGoalOnce(t *testing.T) {
	out := mergeTriggeredRuns(sameTaskFires(5))
	if got := strings.Count(out.Message, longGoal); got != 1 {
		t.Fatalf("same-task goal should appear exactly once in a by-task merge, got %d", got)
	}
}

func TestFinalTriggerMessageSingleFirePrependsHeaderOnce(t *testing.T) {
	item := sameTaskFires(1)[0]
	msg := finalTriggerMessage(item)
	if got := strings.Count(msg, longGoal); got != 1 {
		t.Fatalf("single fire should carry the task goal exactly once, got %d", got)
	}
	if !strings.HasPrefix(msg, "【任务 #72") {
		t.Fatalf("single fire should be prefixed with the task-context header: %q", msg)
	}
}

func TestTaskContextHeaderEmptyForIntervalFire(t *testing.T) {
	if h := taskContextHeader(0, "", ""); h != "" {
		t.Fatalf("interval/none trigger (no task) must produce no header, got %q", h)
	}
	// An interval fire's message must pass through untouched.
	item := triggerruntime.Run{Message: "定时触发正文"}
	if finalTriggerMessage(item) != "定时触发正文" {
		t.Fatalf("interval fire message must pass through unchanged")
	}
}

func TestTaskContextHeaderTruncatesLongGoal(t *testing.T) {
	huge := strings.Repeat("很", 5000)
	h := taskContextHeader(72, "d", huge)
	if len([]rune(h)) > 800 { // 200 desc + 500 goal + 截断标记/装饰，远小于 5000
		t.Fatalf("header should be bounded even for a huge goal, got %d runes", len([]rune(h)))
	}
}

func TestCoalesceModes(t *testing.T) {
	s := &service{}
	items := func() []triggerruntime.Run {
		return []triggerruntime.Run{
			{AgentKey: "a", TaskID: 1, TaskDesc: "d", TaskGoal: "g", Message: "A", Mergeable: true},
			{AgentKey: "a", TaskID: 2, TaskDesc: "d", TaskGoal: "g", Message: "B", Mergeable: true},
			{AgentKey: "a", TaskID: 1, TaskDesc: "d", TaskGoal: "g", Message: "C", Mergeable: true},
			{AgentKey: "a", Message: "D"},
		}
	}

	t.Run("none takes one", func(t *testing.T) {
		got, rest := s.Coalesce(items(), triggerruntime.Behavior{MergeMode: "none"})
		if got.Message != "【任务 #1 d（目标：g）】\nA" || len(rest) != 3 {
			t.Fatalf("got %q rest=%d", got.Message, len(rest))
		}
	})
	t.Run("by_task groups same task", func(t *testing.T) {
		got, rest := s.Coalesce(items(), triggerruntime.Behavior{MergeMode: "by_task"})
		if !strings.Contains(got.Message, "合并了任务 #1") || len(rest) != 2 {
			t.Fatalf("got %q rest=%d", got.Message, len(rest))
		}
	})
	t.Run("all groups the queue", func(t *testing.T) {
		got, rest := s.Coalesce(items(), triggerruntime.Behavior{MergeMode: "all"})
		if !strings.Contains(got.Message, "共 3 个任务") || len(rest) != 0 {
			t.Fatalf("got %q rest=%d", got.Message, len(rest))
		}
	})
	t.Run("parallel takes one", func(t *testing.T) {
		got, rest := s.Coalesce(items(), triggerruntime.Behavior{RunMode: "parallel", MergeMode: "all"})
		if got.Message != "【任务 #1 d（目标：g）】\nA" || len(rest) != 3 {
			t.Fatalf("got %q rest=%d", got.Message, len(rest))
		}
	})
}
