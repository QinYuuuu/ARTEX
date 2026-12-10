package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Autumn-27/artex/common/contracts"
	"github.com/Autumn-27/artex/component/skillsync"
	actool "github.com/Autumn-27/norma/tool"
)

const managedSkillMessage = "当前 Skill 由 Git 仓库管理；bot 请用 get_skill_git_source 读取版本，再通过 push_skill_changes 提交修改。页面内容只读，Agent 可见性仍可单独配置"

func (s *Server) skillRoot() string {
	if s.skillSync != nil {
		return s.skillSync.Root()
	}
	return s.skillDir
}

func (s *Server) managedSkills() bool {
	return s.skillSync != nil && s.skillSync.Status().Managed
}

func (s *Server) allowSkillWrite(w http.ResponseWriter) bool {
	if s.managedSkills() {
		writeErr(w, http.StatusConflict, managedSkillMessage)
		return false
	}
	return true
}

func (s *Server) skillGitStatus(w http.ResponseWriter, r *http.Request) {
	if s.skillSync == nil {
		writeErr(w, 503, "Skill Git 同步未初始化")
		return
	}
	writeJSON(w, 200, s.skillSync.Status())
}

func (s *Server) skillGitSync(w http.ResponseWriter, r *http.Request) {
	if s.skillSync == nil {
		writeErr(w, 503, "Skill Git 同步未初始化")
		return
	}
	if err := s.skillSync.Start(s.ctx); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, skillsync.ErrBusy) {
			status = http.StatusConflict
		}
		writeErr(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, s.skillSync.Status())
}

func (s *Server) toolGetSkillGitSource() actool.CoreTool {
	return roTool("get_skill_git_source", "读取 Skill Git 配置、当前已加载的 commit 和只读技能目录。修改前先读取此版本的文件，使用 push_skill_changes 提交。", objSchema(nil),
		func(_ context.Context, _ json.RawMessage) (actool.Result, error) {
			if s.skillSync == nil {
				return actool.Errorf("Skill Git 同步未初始化"), nil
			}
			status := s.skillSync.Status()
			return jsonResult(map[string]any{"status": status, "skill_root": status.SkillRoot})
		})
}

func (s *Server) toolSyncSkillGitSource() actool.CoreTool {
	return wrTool("sync_skill_git_source", "开始同步 Skill 仓库。异步执行，使用 get_skill_git_source 查询结果；冲突后先同步并读取新版本，再重新准备修改。", objSchema(nil),
		func(_ context.Context, _ json.RawMessage) (actool.Result, error) {
			if s.skillSync == nil {
				return actool.Errorf("Skill Git 同步未初始化"), nil
			}
			if err := s.skillSync.Start(s.ctx); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonResult(s.skillSync.Status())
		})
}

func (s *Server) toolPushSkillChanges() actool.CoreTool {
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
			if s.skillSync == nil {
				return actool.Errorf("Skill Git 同步未初始化"), nil
			}
			var change contracts.SkillChangeSet
			if err := json.Unmarshal(input, &change); err != nil {
				return actool.Errorf("无效的技能变更参数"), nil
			}
			result, err := s.skillSync.PushChanges(ctx, change)
			if err != nil {
				out, encodeErr := jsonResult(map[string]any{"result": result, "error": err.Error()})
				out.IsError = true
				return out, encodeErr
			}
			// Publishing and local activation are separate: a failed/busy sync must
			// never turn an already successful Git push into an apparent failure.
			syncErr := s.skillSync.Start(s.ctx)
			out := map[string]any{"result": result, "sync_started": syncErr == nil}
			if syncErr != nil {
				out["sync_error"] = syncErr.Error()
			}
			return jsonResult(out)
		})
}
