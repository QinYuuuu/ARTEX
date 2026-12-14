package siderequest

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"strings"
	"testing"

	llmpool "github.com/Autumn-27/artex/builder/llm/pool"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/internal/testutil"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
)

func TestCheckpointDeepCopyAndBoundaries(t *testing.T) {
	var snapshots []dto.SideQuestionSnapshot
	p := BindProvider(&testutil.LLMProvider{CompleteFunc: func(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
		return testutil.AssistantText("finished"), "end_turn", llm.Usage{}, nil
	}}, dto.ModelConfig{Model: "actual"}, 0, "direct")
	ctx := WithPublisher(t.Context(), func(s dto.SideQuestionSnapshot) { snapshots = append(snapshots, s) })
	ctx, deps := AttachCapture(ctx, dto.SideQuestionParent{ConversationID: 1}, harness.QueryDeps{}, p)
	req := testutil.SideRequestFixture()
	if _, _, _, err := deps.CallModelSync(ctx, req); err != nil {
		t.Fatal(err)
	}
	if len(snapshots) != 2 || snapshots[1].Request.Messages[len(snapshots[1].Request.Messages)-1].Text() != "finished" {
		t.Fatalf("checkpoints: %+v", snapshots)
	}
	before, _ := json.Marshal(snapshots)
	req.System[0] = "mutated"
	*req.Temperature = 2
	req.Stop[0] = "bad"
	req.Messages[2].Content[1].Input[2] = 'X'
	req.Messages[3].Content[0].Content[0].Text = "mutated"
	req.Tools[0].InputSchema["properties"].(map[string]any)["url"].(map[string]any)["type"] = "number"
	after, _ := json.Marshal(snapshots)
	if string(before) != string(after) {
		t.Fatal("published checkpoint aliases structured input")
	}
	// Auxiliary/compaction calls lack the model-attempt marker.
	_, _, _, _ = p.Complete(ctx, llm.CompletionRequest{Messages: []llm.Message{llm.UserText("summary request")}})
	if len(snapshots) != 2 {
		t.Fatal("auxiliary completion replaced snapshot")
	}
	terminal := testutil.SideRequestFixture().Messages[1:]
	terminal = append(terminal, testutil.AssistantText("terminal answer"))
	FinishCapture(ctx, terminal)
	last := snapshots[len(snapshots)-1]
	if last.Request.Messages[0].Text() != "<system-reminder>date</system-reminder>" || len(last.Request.Messages) != 5 {
		t.Fatalf("terminal/reminder duplication: %+v", last.Request.Messages)
	}
	raw, err := json.Marshal(last)
	if err != nil || !strings.Contains(string(raw), "verified asset") {
		t.Fatal("terminal lost paired tool result")
	}
}

func TestSnapshotExcludesPartialStreamAndSelectsPoolMember(t *testing.T) {
	var snapshots []dto.SideQuestionSnapshot
	failed := BindProvider(&testutil.LLMProvider{StreamFunc: func(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
		return func(y func(llm.StreamEvent, error) bool) { y(llm.StreamEvent{}, errors.New("HTTP 503 unavailable")) }
	}}, dto.ModelConfig{Model: "failed", Stream: true}, 1, "failed")
	good := BindProvider(&testutil.LLMProvider{StreamFunc: func(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
		return func(y func(llm.StreamEvent, error) bool) {
			if !y(llm.StreamEvent{Type: llm.SETextDelta, Text: "complete"}, nil) {
				return
			}
			y(llm.StreamEvent{Type: llm.SEMessageStop}, nil)
		}
	}}, dto.ModelConfig{Model: "selected", Stream: true}, 2, "selected")
	pool := llmpool.New([]*llmpool.Member{{ID: 1, Name: "failed", Rank: 2, Prov: failed}, {ID: 2, Name: "selected", Rank: 1, Prov: good}}, nil)
	ctx := WithPublisher(t.Context(), func(s dto.SideQuestionSnapshot) { snapshots = append(snapshots, s) })
	ctx, deps := AttachCapture(ctx, dto.SideQuestionParent{ConversationID: 2}, harness.QueryDeps{}, pool)
	for ev, err := range deps.CallModel(ctx, testutil.SideRequestFixture()) {
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(snapshots[len(snapshots)-1])
		if err != nil {
			t.Fatal(err)
		}
		if ev.Type == llm.SETextDelta && strings.Contains(string(raw), "complete") {
			t.Fatal("partial reply published")
		}
	}
	if last := snapshots[len(snapshots)-1]; last.Model.ProfileID != 2 || last.Model.Model != "selected" || !last.Model.Streaming || last.Model.Identity == "" || last.Request.Messages[len(last.Request.Messages)-1].Text() != "complete" {
		t.Fatalf("wrong selected model/checkpoint: %+v", last)
	}
	count := len(snapshots)
	for range deps.CallModel(ctx, testutil.SideRequestFixture()) {
		break
	}
	if len(snapshots) != count+2 || len(snapshots[len(snapshots)-1].Request.Messages) != len(testutil.SideRequestFixture().Messages) {
		t.Fatal("consumer stop published partial reply")
	}
}
