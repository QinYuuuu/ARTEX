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

var AbortChatTurnFinished = &AbortCause{
	Code:  "chat_turn_finished",
	Short: "本轮对话已正常结束并释放 context",
	Text:  "本轮对话已正常结束，服务端正在释放该轮 context 资源。这不是运行中断；若它出现在中断消息中，说明取消与收场事件发生了竞态",
}
