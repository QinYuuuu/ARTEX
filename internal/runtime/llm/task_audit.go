package llm

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

type llmAuditProfile struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Format string `json:"format"`
	Model  string `json:"model"`
}

type llmTransitionAudit struct {
	Mode     string           `json:"mode"` // automatic | manual | exhausted
	Reason   string           `json:"reason"`
	Previous *llmAuditProfile `json:"previous,omitempty"`
	Next     *llmAuditProfile `json:"next,omitempty"`
}

type llmActivityMetadata struct {
	LLMTransition llmTransitionAudit `json:"llm_transition"`
}

type auditProfiles interface {
	ProfileByID(int64) (*db.LLMProfile, error)
}

// ManualSwitchActivity uses the same public profile fields and metadata
// envelope as automatic transitions. The caller owns publication.
func ManualSwitchActivity(profiles auditProfiles, previousID, nextID *int64) taskruntime.Activity {
	previous := auditProfile(profiles, previousID)
	next := auditProfile(profiles, nextID)
	summary := fmt.Sprintf("用户手动将任务 LLM 从 %s 切换到 %s", llmAuditProfileLabel(previous), llmAuditProfileLabel(next))
	return transitionActivity("manual", "用户手动切换任务 LLM", previous, next, summary, false)
}

func (r *taskRouter) emitTaskLLMTransition(t taskruntime.Handle, transition db.TaskLLMTransition, cause error) {
	if t == nil {
		return
	}
	previous := auditProfile(r.models.profiles, &transition.PreviousProfileID)
	next := auditProfile(r.models.profiles, transition.NextProfileID)
	mode := "automatic"
	summary := fmt.Sprintf("%s 额度不足", llmAuditProfileLabel(previous))
	if transition.NextProfileID != nil {
		summary += fmt.Sprintf("，后续调用切换到 %s", llmAuditProfileLabel(next))
	} else {
		mode = "exhausted"
		summary += "，配置链已耗尽"
	}
	r.control.EmitActivity(t, transitionActivity(mode, cause.Error(), previous, next, summary, transition.ChainExhausted))
	log.Printf("[llm-failover] task %s: %s", t.TaskID(), summary)
}

func transitionActivity(mode, reason string, previous, next *llmAuditProfile, summary string, failed bool) taskruntime.Activity {
	metadata, _ := json.Marshal(llmActivityMetadata{LLMTransition: llmTransitionAudit{
		Mode: mode, Reason: reason, Previous: previous, Next: next,
	}})
	kind, detail := "llm_switch", reason
	if mode == "exhausted" {
		kind = "llm_failover"
	}
	if mode == "manual" {
		detail = summary
	}
	return taskruntime.Activity{Worker: "system", Kind: kind, IsError: failed, Summary: summary, Detail: detail, Metadata: metadata}
}

func auditProfile(profiles auditProfiles, id *int64) *llmAuditProfile {
	if profiles == nil || id == nil || *id <= 0 {
		return nil
	}
	p, err := profiles.ProfileByID(*id)
	if err != nil || p == nil {
		return &llmAuditProfile{ID: *id, Name: fmt.Sprintf("配置 #%d", *id)}
	}
	return &llmAuditProfile{ID: p.ID, Name: p.Name, Format: p.Format, Model: p.Model}
}

func llmAuditProfileLabel(profile *llmAuditProfile) string {
	if profile == nil {
		return "默认配置"
	}
	name := profile.Name
	if name == "" {
		name = fmt.Sprintf("配置 #%d", profile.ID)
	}
	detail := make([]string, 0, 2)
	if profile.Format != "" {
		detail = append(detail, profile.Format)
	}
	if profile.Model != "" {
		detail = append(detail, profile.Model)
	}
	if len(detail) == 0 {
		return name
	}
	return fmt.Sprintf("%s（%s）", name, strings.Join(detail, " / "))
}
