package settings

import (
	"context"
	"strings"
	"time"

	"github.com/Autumn-27/artex/builder/websearch"
	"github.com/Autumn-27/artex/common/dto"
)

// TestWebSearch probes unsaved settings without persisting or publishing them.
// Provider errors are results, preserving the test button's HTTP 200 contract.
func (s *service) TestWebSearch(ctx context.Context, in dto.WebSearchTestInput) dto.WebSearchTestResult {
	bound, err := s.withRuntime()
	if err != nil {
		return dto.WebSearchTestResult{Error: err.Error()}
	}
	s = bound
	_, backend, braveKey, tavilyKey, _ := s.webSearch()
	if strings.TrimSpace(in.Backend) != "" {
		backend = in.Backend
	}
	if strings.TrimSpace(in.BraveKey) != "" {
		braveKey = in.BraveKey
	}
	if strings.TrimSpace(in.TavilyKey) != "" {
		tavilyKey = in.TavilyKey
	}
	// Empty proxy means direct, including when a proxy has previously been saved.
	cfg := websearch.Config{Backend: backend, Proxy: strings.TrimSpace(in.Proxy), BraveAPIKey: braveKey, TavilyAPIKey: tavilyKey}
	wall, query := 30*time.Second, "test"
	if strings.TrimSpace(backend) == "deepseek" {
		if s.profiles != nil {
			if profile, err := s.profiles.ActiveProfile(); err == nil && profile != nil {
				cfg.DeepSeekBaseURL, cfg.DeepSeekAPIKey, cfg.DeepSeekModel = profile.BaseURL, profile.APIKey, profile.Model
			}
		}
		wall, query = 120*time.Second, "DeepSeek company official website"
	}
	ctx, cancel := context.WithTimeout(ctx, wall)
	defer cancel()
	count, err := s.search.Probe(ctx, cfg, query, 3)
	out := dto.WebSearchTestResult{Backend: backend}
	if err != nil {
		out.Error = err.Error()
		return out
	}
	if count == 0 {
		out.Error = "搜索返回 0 条结果（可能被限流或代理不通）"
		return out
	}
	out.OK, out.Count = true, count
	return out
}
