package hosttool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Autumn-27/artex/builder/file/skills"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	skillcomponent "github.com/Autumn-27/artex/component/skill"
	actool "github.com/Autumn-27/norma/tool"
)

type Skills struct {
	Context context.Context
	Sync    component.SkillSync
	Files   skills.Store
}

func (s Skills) Tools() []actool.CoreTool {
	return []actool.CoreTool{
		s.toolCreateSkill(),
		s.toolUpdateSkillFile(),
		s.toolGetSkillGitSource(),
		s.toolSyncSkillGitSource(),
		s.toolPushSkillChanges(),
	}
}

func (s Skills) managedSkills() bool {
	return s.Sync != nil && s.Sync.Status().Managed
}

func (s Skills) toolGetSkillGitSource() actool.CoreTool {
	return roTool("get_skill_git_source", "读取 Skill Git 配置、当前已加载的 commit 和只读技能目录。修改前先读取此版本的文件，使用 push_skill_changes 提交。", objSchema(nil),
		func(_ context.Context, _ json.RawMessage) (actool.Result, error) {
			if s.Sync == nil {
				return actool.Errorf("Skill Git 同步未初始化"), nil
			}
			status := s.Sync.Status()
			return jsonResult(map[string]any{"status": status, "skill_root": status.SkillRoot})
		})
}

func (s Skills) toolSyncSkillGitSource() actool.CoreTool {
	return wrTool("sync_skill_git_source", "开始同步 Skill 仓库。异步执行，使用 get_skill_git_source 查询结果；冲突后先同步并读取新版本，再重新准备修改。", objSchema(nil),
		func(_ context.Context, _ json.RawMessage) (actool.Result, error) {
			if s.Sync == nil {
				return actool.Errorf("Skill Git 同步未初始化"), nil
			}
			if err := s.Sync.Start(s.Context); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonResult(s.Sync.Status())
		})
}

func (s Skills) toolPushSkillChanges() actool.CoreTool {
	return wrTool("push_skill_changes",
		"按用户指令，将技能文件修改提交并推送到 skill_git_source.branch（默认 main）。必须提供读取文件时的 base_commit。远端已变化则返回冲突，保留草稿，不自动合并；不要仅替换 base_commit 重试，应读取新版本重新处理改动。一次性提交全部文件，不写正在使用的技能目录。需要 push_enabled 和具有推送权限的认证。",
		objSchema(map[string]any{
			"base_commit": strParam("修改所基于的完整 commit，由 get_skill_git_source 查询"),
			"message":     strParam("说明修改目的的 Git 提交信息"),
			"files": map[string]any{"type": "array", "minItems": 1, "maxItems": 100, "items": objSchema(map[string]any{
				"path":       strParam("仓库相对路径，必须位于技能目录内，例如 report-summary/SKILL.md"),
				"content":    strParam("新建或修改时提供完整文本；删除时省略"),
				"delete":     map[string]any{"type": "boolean", "description": "删除该文件；默认 false"},
				"executable": map[string]any{"type": "boolean", "description": "可选：设置脚本可执行位；省略时保留原权限"},
			}, "path")},
		}, "base_commit", "message", "files"),
		func(ctx context.Context, input json.RawMessage) (actool.Result, error) {
			if s.Sync == nil {
				return actool.Errorf("Skill Git 同步未初始化"), nil
			}
			var change dto.SkillChangeSet
			if err := json.Unmarshal(input, &change); err != nil {
				return actool.Errorf("无效的技能变更参数"), nil
			}
			result, err := s.Sync.PushChanges(ctx, change)
			if err != nil {
				out, encodeErr := jsonResult(map[string]any{"result": result, "error": err.Error()})
				out.IsError = true
				return out, encodeErr
			}
			// Publishing and local activation are separate: a failed/busy sync must
			// never turn an already successful Git push into an apparent failure.
			syncErr := s.Sync.Start(s.Context)
			out := map[string]any{"result": result, "sync_started": syncErr == nil}
			if syncErr != nil {
				out["sync_error"] = syncErr.Error()
			}
			return jsonResult(out)
		})
}
func (s Skills) toolCreateSkill() actool.CoreTool {
	return wrTool("create_skill",
		"创建一个新 skill(写 SKILL.md，agentskills.io 规范)。name 小写字母/数字/连字符。",
		objSchema(map[string]any{
			"name":         strParam("skill 名(小写字母开头，字母/数字/连字符)"),
			"description":  strParam("skill 描述(必填，说明它做什么/何时用)"),
			"instructions": strParam("Markdown 正文说明(可选)"),
		}, "name", "description"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct{ Name, Description, Instructions string }
			if s.managedSkills() {
				return actool.Errorf(skillcomponent.ManagedMessage), nil
			}
			_ = json.Unmarshal(in, &a)
			if !skillcomponent.ValidName(a.Name) {
				return actool.Errorf("skill 名不合法(小写字母开头，仅字母/数字/连字符，≤64)"), nil
			}
			if strings.TrimSpace(a.Description) == "" {
				return actool.Errorf("description 必填"), nil
			}
			if err := s.Files.Stat(a.Name); err == nil {
				return actool.Errorf("skill 已存在: " + a.Name), nil
			}
			var b strings.Builder
			b.WriteString("---\n")
			fmt.Fprintf(&b, "name: %s\n", a.Name)
			fmt.Fprintf(&b, "description: %s\n", a.Description)
			b.WriteString("---\n")
			if strings.TrimSpace(a.Instructions) != "" {
				b.WriteString(a.Instructions)
			} else {
				fmt.Fprintf(&b, "## %s\n\n1. \n2. \n3. \n", a.Name)
			}
			if err := s.Files.Create(a.Name, []byte(b.String())); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text("skill created: " + a.Name), nil
		})
}

func (s Skills) toolUpdateSkillFile() actool.CoreTool {
	return wrTool("update_skill_file",
		"写/覆盖某个 skill 内的一个文件(默认 SKILL.md)。用于修改技能内容或加脚本/引用。",
		objSchema(map[string]any{
			"name":    strParam("skill 名"),
			"file":    strParam("相对路径(可选，默认 SKILL.md，如 scripts/run.py)"),
			"content": strParam("文件完整内容"),
		}, "name", "content"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct{ Name, File, Content string }
			if s.managedSkills() {
				return actool.Errorf(skillcomponent.ManagedMessage), nil
			}
			_ = json.Unmarshal(in, &a)
			if !skillcomponent.ValidName(a.Name) {
				return actool.Errorf("skill 名不合法"), nil
			}
			if err := s.Files.Stat(a.Name); os.IsNotExist(err) {
				return actool.Errorf("skill 不存在: " + a.Name), nil
			}
			rel := strings.TrimSpace(a.File)
			if rel == "" {
				rel = "SKILL.md"
			}
			clean, msg := skillcomponent.RelativePath(rel)
			if msg != "" {
				return actool.Errorf("非法路径: " + msg), nil
			}
			full := filepath.Join(a.Name, clean)
			if err := s.Files.Mkdir(filepath.Dir(full)); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if err := s.Files.Write(full, []byte(a.Content)); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text("skill file written: " + a.Name + "/" + clean), nil
		})
}
