// Package skill shares local write rules between management and host tools.
package skill

import (
	"fmt"
	"os"
	"strings"

	skillfiles "github.com/Autumn-27/artex/builder/file/skills"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

const ManagedMessage = "当前 Skill 由 Git 仓库管理；bot 请用 get_skill_git_source 读取版本，再通过 push_skill_changes 提交修改。页面内容只读，Agent 可见性仍可单独配置"

// Editor is constructed for one write with the current managed status.
type Editor struct {
	Files   skillfiles.Store
	Managed bool
}

func (s Editor) CheckWrite() error {
	if s.Managed {
		return apperrors.New(apperrors.Conflict, ManagedMessage)
	}
	return nil
}

func (s Editor) Create(body dto.SkillCreate) (string, error) {
	if err := s.CheckWrite(); err != nil {
		return "", err
	}
	if !ValidName(body.Name) {
		return "", apperrors.ErrSkillCreateName
	}
	if strings.TrimSpace(body.Description) == "" {
		return "", apperrors.ErrSkillDescription
	}
	skillPath := body.Name
	if err := s.Files.Stat(skillPath); err == nil {
		return "", apperrors.ErrSkillExists
	}
	if strings.TrimSpace(body.Instructions) == "" {
		body.Instructions = fmt.Sprintf("## %s\n\n<!-- Describe step-by-step instructions in Markdown. -->\n\n1. \n2. \n3. \n", body.Name)
	}
	if err := s.Files.Create(skillPath, skillfiles.Encode(body)); err != nil {
		return "", err
	}
	return body.Name, nil
}

func (s Editor) WriteFile(name, file, content string) error {
	if err := s.CheckWrite(); err != nil {
		return err
	}
	if !ValidName(name) {
		return apperrors.ErrSkillName
	}
	if err := s.Files.Stat(name); os.IsNotExist(err) {
		return apperrors.New(apperrors.NotFound, "skill not found")
	}
	return s.Files.WriteFile(name, file, []byte(content))
}
