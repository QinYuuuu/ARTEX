package testutil

import (
	"context"
	"encoding/json"
	"iter"

	"github.com/Autumn-27/norma/llm"
)

// LLMProvider supplies scripted responses for streaming and synchronous tests.
type LLMProvider struct {
	StreamFunc   func(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error]
	CompleteFunc func(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error)
}

func (p *LLMProvider) Stream(ctx context.Context, r llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return p.StreamFunc(ctx, r)
}

func (p *LLMProvider) Complete(ctx context.Context, r llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	return p.CompleteFunc(ctx, r)
}

// AssistantText returns a single text reply.
func AssistantText(text string) llm.Message {
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock(text)}}
}

// SideRequestFixture includes mutable model options and a paired tool call and result.
func SideRequestFixture() llm.CompletionRequest {
	temp := 0.3
	return llm.CompletionRequest{
		System: []string{"system"}, Temperature: &temp, MaxTokens: 128, Stop: []string{"END"},
		Messages: []llm.Message{
			llm.UserText("<system-reminder>date</system-reminder>"), llm.UserText("read asset"),
			{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
				{Type: llm.BlockThinking, Thinking: "reason", Signature: "signed"},
				{Type: llm.BlockToolUse, ID: "tool-1", Name: "read", Input: json.RawMessage(`{"url":"fixture"}`)},
			}},
			{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.ToolResultText("tool-1", "verified asset", false)}},
		},
		Tools: []llm.ToolSchema{{Name: "read", InputSchema: map[string]any{
			"properties": map[string]any{"url": map[string]any{"type": "string"}},
		}}},
	}
}
