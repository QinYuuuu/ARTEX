package errors

// AbortCause describes a named cancellation shared by lifecycle owners.
type AbortCause struct {
	Code  string
	Short string
	Text  string
}

func (c *AbortCause) Error() string { return c.Text }

var AbortChatStoppedByUser = &AbortCause{
	Code:  "chat_stopped_by_user",
	Short: "用户停止了本轮对话",
	Text:  "用户点击了停止，主动中止本轮主 Agent 或会话 Agent 运行。已经产生的活动记录会保留，可以继续发送下一条消息",
}

var AbortChatPausedWithTask = &AbortCause{
	Code: "chat_paused_with_task", Short: "任务暂停并中止了主 Agent 对话",
	Text: "用户暂停任务时，正在运行的主 Agent 对话也被同步取消。已经产生的活动记录会保留；恢复任务后不会自动重放本轮消息",
}

var AbortChatTurnFinished = &AbortCause{
	Code:  "chat_turn_finished",
	Short: "本轮对话已正常结束并释放 context",
	Text:  "本轮对话已正常结束，服务端正在释放该轮 context 资源。这不是运行中断；若它出现在中断消息中，说明取消与收场事件发生了竞态",
}

var AbortTaskDeleted = &AbortCause{
	Code:  "task_deleted",
	Short: "任务被删除",
	Text:  "任务正在删除（DELETE /api/tasks/{id}），删除屏障已取消该任务正在运行的 Planner、Worker 和主 Agent；本次运行结果不会再被使用",
}

var AbortSettleDrainTimeout = &AbortCause{
	Code:  "settle_drain_timeout",
	Short: "任务超时收尾的等待时间已用尽",
	Text:  "任务到达 timeout 后等待正在运行的 Worker 优雅收尾，但 90 秒 drain 宽限仍不足，因此执行硬取消；意图会标记为 exhausted，收尾阶段已经写入的事实和资产会保留",
}

var AbortPausedRaceGuard = &AbortCause{
	Code:  "paused_race_guard",
	Short: "任务暂停期间拒绝启动新运行",
	Text:  "任务处于暂停状态时，引擎拒绝发出新的执行 context，用于防止 claim 与暂停之间的竞态导致 Worker 继续启动；已领取的意图会退回 frontier",
}

var AbortKilledByPlanner = &AbortCause{
	Code:  "killed_by_planner",
	Short: "规划者终止了这条意图",
	Text:  "规划者调用 kill_work 主动终止了这条意图，通常表示方向跑偏或已无继续价值；意图会标记为 stopped，不会自动重新领取",
}

var AbortWorkPausedByUser = &AbortCause{
	Code:  "work_paused_by_user",
	Short: "用户暂停了这条 Worker 意图",
	Text:  "用户暂停了正在运行的 Worker。本次调用被取消，意图转为 paused；已经登记的意图、事实、漏洞和活动记录全部保留，恢复后从头重新执行",
}

var AbortWorkCancelledByUser = &AbortCause{
	Code:  "work_cancelled_by_user",
	Short: "用户删除了这条 Worker 意图",
	Text:  "用户删除了正在运行的 Worker。本次调用被取消；Worker 退出写入区后，服务端按用户选择的删除模式处理该意图——假删除仅标记为已删除并保留全部产出，真删除会级联移除该意图及仅由它支撑的下游节点",
}

var AbortWorkFinished = &AbortCause{
	Code:  "work_finished",
	Short: "Worker 已正常结束并释放 context",
	Text:  "Worker 已正常结束，引擎在 detachWork 中释放其 context 资源。这不是运行中断；若它出现在中断消息中，说明取消与收场事件发生了竞态",
}
