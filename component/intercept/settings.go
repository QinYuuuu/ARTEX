package intercept

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	interceptruntime "github.com/Autumn-27/artex/internal/runtime/intercept"
)

// setEnabledTools persists the list of tool names that should enter the intercept
// rule system, then invalidates the cache so the next call picks up the new list.
func (s *service) setEnabledTools(tools []string) error {
	b, err := json.Marshal(tools)
	if err != nil {
		return err
	}
	if err := s.settings.SetSetting(interceptruntime.SettingEnabledTools, string(b)); err != nil {
		return err
	}
	s.runtime.Invalidate()
	return nil
}

// setJudgeConfig persists the judge configuration. An empty Prompt clears the
// override (the built-in template is used again).
func (s *service) setJudgeConfig(c dto.InterceptJudgeConfig) error {
	if err := s.settings.SetBool(interceptruntime.SettingJudgeEnabled, c.Enabled); err != nil {
		return err
	}
	if err := s.settings.SetSetting(interceptruntime.SettingJudgeProfileID, strconv.FormatInt(c.ProfileID, 10)); err != nil {
		return err
	}
	// Store the prompt only when it differs from the built-in template, so version
	// updates to interceptruntime.DefaultJudgePrompt flow through for users who never customized it.
	promptToStore := ""
	if strings.TrimSpace(c.Prompt) != "" && strings.TrimSpace(c.Prompt) != strings.TrimSpace(interceptruntime.DefaultJudgePrompt) {
		promptToStore = c.Prompt
	}
	if err := s.settings.SetSetting(interceptruntime.SettingJudgePrompt, promptToStore); err != nil {
		return err
	}
	if err := s.settings.SetSetting(interceptruntime.SettingJudgeTimeoutSecs, strconv.Itoa(c.TimeoutSeconds)); err != nil {
		return err
	}
	if err := s.settings.SetSetting(interceptruntime.SettingJudgeFailAction, c.FailAction); err != nil {
		return err
	}
	if err := s.settings.SetSetting(interceptruntime.SettingJudgeAskTimeoutSecs, strconv.Itoa(c.AskTimeoutSeconds)); err != nil {
		return err
	}
	if err := s.settings.SetSetting(interceptruntime.SettingJudgeAskTimeoutAction, c.AskTimeoutAction); err != nil {
		return err
	}
	return nil
}

// decide resolves a pending request. Called by the HTTP decide endpoint.
func (s *service) decide(pendingID int64, allowed bool) error {
	status := "denied"
	if allowed {
		status = "allowed"
	}
	action, reason := "deny", "人工拒绝执行"
	if allowed {
		action, reason = "allow", "人工允许执行"
	}
	resolved, err := s.store.ResolveIntercept(pendingID, status, action, reason)
	if err != nil {
		return err
	}
	if !resolved {
		return errAlreadyDecided
	}
	s.runtime.ResolvePending(pendingID, allowed)
	return nil
}
