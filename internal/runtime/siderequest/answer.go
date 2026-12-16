package siderequest

import (
	"context"
	"errors"
	"strings"

	"github.com/Autumn-27/norma/llm"
)

// responder uses the model selected by the main run. It has no tool executor,
// transcript writer or failover chain.
type responder struct {
	provider     llm.Provider
	outputTokens int
}

type modelAnswer struct {
	Text    string
	Usage   llm.Usage
	ToolUse bool
}

func (s responder) answer(ctx context.Context, req llm.CompletionRequest, streaming bool, update func(modelAnswer)) (out modelAnswer, err error) {
	if streaming {
		complete := false
		for ev, streamErr := range s.provider.Stream(ctx, req) {
			if streamErr != nil {
				err = streamErr
				break
			}
			switch ev.Type {
			case llm.SETextDelta:
				out.Text += ev.Text
			case llm.SEToolUseStart:
				out.ToolUse = true
			case llm.SEMessageStart, llm.SEMessageDelta:
				out.Usage.Add(ev.Usage)
			case llm.SEMessageStop:
				complete = true
			}
			if update != nil {
				update(out)
			}
			if ctx.Err() != nil {
				err = ctx.Err()
				break
			}
		}
		if err == nil && !complete {
			err = errors.New("模型响应中断，请重新提问")
		}
	} else {
		var msg llm.Message
		msg, _, out.Usage, err = s.provider.Complete(ctx, req)
		out.Text, out.ToolUse = msg.Text(), len(msg.ToolUses()) > 0
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err == nil && strings.TrimSpace(out.Text) == "" {
		if out.ToolUse {
			out.Text = "当前旁路提问不能执行工具操作，请在主会话中发出操作请求。"
		} else {
			err = errors.New("模型没有返回回答")
		}
	}
	return out, err
}
