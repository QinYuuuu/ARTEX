package skills

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
)

// SourceConfig captures only the startup-selected path. Each Read loads the
// current dynamic section, preserving live edits without reloading startup values.
type SourceConfig struct{ path string }

func NewSourceConfig(cfg *config.Config) *SourceConfig { return &SourceConfig{path: cfg.FilePath} }

func (s *SourceConfig) Read() (dto.SkillGitSource, error) {
	file := struct {
		Source dto.SkillGitSource `json:"skill_git_source"`
	}{Source: dto.SkillGitSource{Branch: "main", IntervalSeconds: 300}}
	data, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return file.Source, nil
	}
	if err != nil {
		return file.Source, fmt.Errorf("read skill_git_source config: %w", err)
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return file.Source, fmt.Errorf("parse skill_git_source config: %w", err)
	}
	return file.Source, nil
}
