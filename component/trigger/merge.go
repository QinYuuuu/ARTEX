package trigger

import (
	"fmt"
	"strings"

	triggerruntime "github.com/Autumn-27/artex/internal/runtime/trigger"
)

// Coalesce selects the next run group from the queue per the agent's behavior and
// assembles its final message. It runs under the runtime queue lock, so it stays
// pure and never blocks or calls back into the queue.
//
//	parallel / none → one head item, no merge
//	by_task         → head + all queued same-task mergeable fires merged into one
//	all             → the ENTIRE queue merged into one run (regardless of task/type)
func (s *service) Coalesce(queue []triggerruntime.Run, behavior triggerruntime.Behavior) (triggerruntime.Run, []triggerruntime.Run) {
	if behavior.RunMode == "parallel" || behavior.MergeMode == "none" {
		return prepare(queue[0]), queue[1:]
	}
	if behavior.MergeMode == "all" {
		return prepare(mergeAllRuns(queue)), queue[:0:0]
	}
	// by_task: head + same-task mergeable fires.
	head := queue[0]
	if !head.Mergeable || head.TaskID == 0 {
		return prepare(head), queue[1:]
	}
	group := []triggerruntime.Run{head}
	rest := queue[:0:0] // keep non-matching items in order
	for _, it := range queue[1:] {
		if it.Mergeable && it.TaskID == head.TaskID {
			group = append(group, it)
		} else {
			rest = append(rest, it)
		}
	}
	return prepare(mergeTriggeredRuns(group)), rest
}

// prepare renders the task-context header exactly once. Merged runs already embed
// their per-task headers and clear taskDesc/taskGoal, so their message is returned
// unchanged.
func prepare(run triggerruntime.Run) triggerruntime.Run {
	run.Message = finalTriggerMessage(run)
	return run
}

// taskContextHeader renders a task's description/goal once. Same-task fires share
// this block, so the scheduler no longer repeats it per event (a long task goal
// times N fires was the dominant bloat). Returns "" for interval/none triggers
// (taskID==0, no task context). desc/goal are truncated to keep even a single copy
// bounded.
func taskContextHeader(taskID int64, desc, goal string) string {
	if desc == "" && goal == "" {
		// No task context to show (interval/none fire, or a merged run that already
		// embedded its per-task headers and cleared these fields).
		return ""
	}
	if goal != "" {
		return fmt.Sprintf("【任务 #%d %s（目标：%s）】", taskID, trunc(desc, 200), trunc(goal, 500))
	}
	return fmt.Sprintf("【任务 #%d %s】", taskID, trunc(desc, 200))
}

// finalTriggerMessage renders the message actually sent to the agent for a single
// (non-merged) fire: the task-context header (written once) followed by the event
// body. Merged runs embed their per-task headers inline and clear taskDesc/taskGoal,
// so this returns their message unchanged.
func finalTriggerMessage(item triggerruntime.Run) string {
	if h := taskContextHeader(item.TaskID, item.TaskDesc, item.TaskGoal); h != "" {
		return h + "\n" + item.Message
	}
	return item.Message
}

// mergeTriggeredRuns folds several same-task event fires into one run: the shared
// task-context header written ONCE, then each fire's event body, so the agent handles
// the task's burst in a single conversation without repeating the (possibly long)
// task description/goal per event.
func mergeTriggeredRuns(items []triggerruntime.Run) triggerruntime.Run {
	if len(items) == 1 {
		return items[0]
	}
	first := items[0]
	var b strings.Builder
	fmt.Fprintf(&b, "【本会话合并了任务 #%d 的 %d 条触发事件，请一并处理】\n", first.TaskID, len(items))
	if h := taskContextHeader(first.TaskID, first.TaskDesc, first.TaskGoal); h != "" {
		fmt.Fprintf(&b, "%s\n", h) // same task → task context appears once
	}
	for i, it := range items {
		fmt.Fprintf(&b, "\n── 触发 %d ──\n%s\n", i+1, it.Message)
	}
	return triggerruntime.Run{
		AgentKey:  first.AgentKey,
		Title:     fmt.Sprintf("合并触发 · task#%d · %d 条", first.TaskID, len(items)),
		Message:   b.String(),
		TaskID:    first.TaskID,
		Mergeable: true,
		// TaskDesc/TaskGoal left empty: header already embedded above.
	}
}

// mergeAllRuns folds the ENTIRE queued burst into one run (merge_mode='all'),
// regardless of type. Events are grouped by task (tasks in first-appearance order,
// events in their original order within a task), so each task's context header — and
// its possibly long description/goal — is written exactly ONCE even when fires from
// different tasks interleave in the queue. Cross-task chronology is not preserved
// (event bodies carry no timestamps, so per-task grouping reads better for the agent).
func mergeAllRuns(items []triggerruntime.Run) triggerruntime.Run {
	if len(items) == 1 {
		return items[0]
	}
	first := items[0]
	order := []int64{}
	groups := map[int64][]triggerruntime.Run{}
	for _, it := range items {
		if _, seen := groups[it.TaskID]; !seen {
			order = append(order, it.TaskID)
		}
		groups[it.TaskID] = append(groups[it.TaskID], it)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "【本会话合并了队列中的 %d 条触发事件（共 %d 个任务），请一并处理】\n", len(items), len(order))
	seq := 0
	for _, tid := range order {
		g := groups[tid]
		if h := taskContextHeader(tid, g[0].TaskDesc, g[0].TaskGoal); h != "" {
			fmt.Fprintf(&b, "\n%s\n", h) // same task → context appears once, even if interleaved
		}
		for _, it := range g {
			seq++
			fmt.Fprintf(&b, "\n── 触发 %d（task#%d）──\n%s\n", seq, tid, it.Message)
		}
	}
	return triggerruntime.Run{
		AgentKey:  first.AgentKey,
		Title:     fmt.Sprintf("合并触发 · 全部 · %d 条", len(items)),
		Message:   b.String(),
		TaskID:    first.TaskID,
		Mergeable: true,
		// TaskDesc/TaskGoal left empty: per-task headers already embedded above.
	}
}
