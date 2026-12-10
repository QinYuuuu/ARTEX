// Package skill owns skill validation, permissions and result assembly.
package skill

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	skillfiles "github.com/Autumn-27/artex/builder/file/skills"
	"github.com/Autumn-27/artex/builder/zip"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	legacy "github.com/Autumn-27/artex/internal/compat/skill"
)

const ManagedMessage = "当前 Skill 由 Git 仓库管理；bot 请用 get_skill_git_source 读取版本，再通过 push_skill_changes 提交修改。页面内容只读，Agent 可见性仍可单独配置"

type service struct {
	files      skillfiles.Store
	store      db.SkillStore
	runtime    legacy.Runtime
	statistics db.StatisticsStore
	archives   db.TaskArchiveStore
}

func New(cfg *config.Config) (component.Skill, error) {
	pg, err := legacydb.Get(cfg)
	if err != nil {
		return nil, fmt.Errorf("create skill component: %w", err)
	}
	runtime, err := legacy.Get(cfg)
	if err != nil {
		return nil, fmt.Errorf("create skill component: %w", err)
	}
	return &service{files: skillfiles.New(cfg), store: pg.Skills(), runtime: runtime,
		statistics: db.NewStatisticsStoreWithDB(pg), archives: db.NewTaskArchiveStoreWithDB(pg)}, nil
}

func (s *service) managed() bool { status, _ := s.runtime.Status(); return status.Managed }

func (s *service) CheckWrite(context.Context) error {
	if s.managed() {
		return apperrors.New(apperrors.Conflict, ManagedMessage)
	}
	return nil
}

func (s *service) CheckName(_ context.Context, name string) error {
	if !ValidName(name) {
		return apperrors.New(apperrors.Invalid, "invalid skill name")
	}
	return nil
}

func (s *service) CheckFile(ctx context.Context, name, file string) error {
	if err := s.CheckName(ctx, name); err != nil {
		return err
	}
	_, msg := RelativePath(file)
	if msg != "" {
		return apperrors.New(apperrors.Invalid, msg)
	}
	return nil
}

func (s *service) ready() error {
	if s.store == nil {
		return apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	return nil
}

func (s *service) GitStatus(context.Context) (dto.SkillSyncStatus, error) {
	status, ok := s.runtime.Status()
	if !ok {
		return dto.SkillSyncStatus{}, apperrors.New(apperrors.Unavailable, "Skill Git 同步未初始化")
	}
	return status, nil
}

func (s *service) GitSync(ctx context.Context) (dto.SkillSyncStatus, error) {
	if _, err := s.GitStatus(ctx); err != nil {
		return dto.SkillSyncStatus{}, err
	}
	// The binding starts work using the owner's lifetime context.
	if err := s.runtime.Start(); err != nil {
		kind := apperrors.Invalid
		if errors.Is(err, apperrors.ErrSkillSyncBusy) {
			kind = apperrors.Conflict
		}
		return dto.SkillSyncStatus{}, apperrors.New(kind, err.Error())
	}
	return s.GitStatus(ctx)
}

func (s *service) List(context.Context) (dto.SkillList, error) {
	records, err := s.files.WithDirectory(s.runtime.Root()).List()
	if err != nil {
		return dto.SkillList{}, err
	}
	stats := map[string]dto.SkillStat{}
	if s.store != nil {
		values, err := s.skillStats()
		if err != nil {
			log.Printf("[skills] 读取调用统计失败: %v", err)
		}
		for _, st := range values {
			stats[st.Skill] = st
		}
	}
	nodes := []dto.SkillFileNode{}
	for _, record := range records {
		node := dto.SkillFileNode{Name: record.Name, Description: record.Description, License: record.License,
			Compatibility: record.Compatibility, MCPs: record.MCPs, Files: record.Files, Agents: []string{}}
		if node.Files == nil {
			node.Files = []string{}
		}
		if st, ok := stats[record.Name]; ok {
			node.Calls, node.Tasks, node.Agents, node.LastUsed = st.Calls, st.Tasks, st.Agents, st.LastUsed
		}
		nodes = append(nodes, node)
	}
	return dto.SkillList{Skills: nodes, ReadOnly: s.managed()}, nil
}

func (s *service) Usage(ctx context.Context, name string, limit int) ([]dto.SkillCall, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if !ValidName(name) {
		return nil, apperrors.New(apperrors.Invalid, "非法 skill 名")
	}
	calls, err := s.store.RecentSkillCalls(ctx, name, limit)
	if err != nil {
		return nil, err
	}
	var out []dto.SkillCall
	if calls != nil {
		out = make([]dto.SkillCall, 0, len(calls))
	}
	for _, c := range calls {
		out = append(out, dto.SkillCall{TS: c.TS, AgentKey: c.AgentKey, TaskID: c.TaskID, SessionID: c.SessionID, ArgsLen: c.ArgsLen})
	}
	return out, nil
}

func (s *service) Missing(_ context.Context, limit int) ([]dto.SkillStat, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	out, err := s.statistics.MissingSkillStats()
	if err != nil {
		return nil, err
	}
	archived, err := s.archives.ArchivedTaskAggregates()
	if err != nil {
		return nil, err
	}
	out = mergeArchivedSkillStats(out, archived, true)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *service) Create(ctx context.Context, body dto.SkillCreate) (string, error) {
	if err := s.CheckWrite(ctx); err != nil {
		return "", err
	}
	if !ValidName(body.Name) {
		return "", apperrors.New(apperrors.Invalid, "skill name must be 1-64 lowercase alphanumeric/hyphen characters, not starting/ending/doubling hyphens")
	}
	if strings.TrimSpace(body.Description) == "" {
		return "", apperrors.New(apperrors.Invalid, "description is required")
	}
	skillPath := body.Name
	if err := s.files.Stat(skillPath); err == nil {
		return "", apperrors.New(apperrors.Conflict, "skill already exists")
	}
	// Build a spec-compliant SKILL.md (agentskills.io format):
	//   YAML frontmatter: name (required), description (required),
	//                     license, compatibility (optional)
	//   Markdown body:    step-by-step instructions
	var sb strings.Builder
	sb.WriteString("---\n")
	fmt.Fprintf(&sb, "name: %s\n", body.Name)
	fmt.Fprintf(&sb, "description: %s\n", body.Description)
	if body.License != "" {
		fmt.Fprintf(&sb, "license: %s\n", body.License)
	}
	if body.Compatibility != "" {
		fmt.Fprintf(&sb, "compatibility: %s\n", body.Compatibility)
	}
	// mcps: MCP servers this skill unlocks on load (skill-gated deferred tools).
	if mcps := cleanStrs(body.MCPs); len(mcps) > 0 {
		fmt.Fprintf(&sb, "mcps: %s\n", strings.Join(mcps, ", "))
	}
	sb.WriteString("---\n")
	if strings.TrimSpace(body.Instructions) != "" {
		sb.WriteString(body.Instructions)
	} else {
		// scaffold a minimal Markdown body so the file is immediately useful
		fmt.Fprintf(&sb, "## %s\n\n", body.Name)
		sb.WriteString("<!-- Describe step-by-step instructions in Markdown. -->\n\n")
		sb.WriteString("1. \n2. \n3. \n")
	}

	if err := s.files.Create(skillPath, []byte(sb.String())); err != nil {
		return "", err
	}
	return body.Name, nil
}

func (s *service) UpdateMeta(ctx context.Context, name string, body dto.SkillMeta) error {
	if err := s.CheckWrite(ctx); err != nil {
		return err
	}
	if err := s.CheckName(ctx, name); err != nil {
		return err
	}
	file := filepath.Join(name, "SKILL.md")
	raw, err := s.files.Read(file)
	if err != nil {
		return apperrors.New(apperrors.NotFound, "skill not found")
	}
	updated, err := rewriteSkillFrontmatter(raw, body.MCPs, body.Description, body.License, body.Compatibility)
	if err != nil {
		return apperrors.New(apperrors.Invalid, err.Error())
	}
	return s.files.Write(file, updated)
}

func (s *service) Delete(ctx context.Context, name string) error {
	if err := s.CheckWrite(ctx); err != nil {
		return err
	}
	if err := s.ready(); err != nil {
		return err
	}
	if err := s.CheckName(ctx, name); err != nil {
		return err
	}
	// Preserve database-before-filesystem ordering; these are separate stores.
	if err := s.store.DeleteSkillVisibility(ctx, name); err != nil {
		return err
	}
	return s.files.Remove(name)
}

func (s *service) ListFiles(ctx context.Context, name string) ([]string, error) {
	if err := s.CheckName(ctx, name); err != nil {
		return nil, err
	}
	filesView := s.files.WithDirectory(s.runtime.Root())
	if err := filesView.Stat(name); os.IsNotExist(err) {
		return nil, apperrors.New(apperrors.NotFound, "skill not found")
	}
	files, err := filesView.Files(name)
	if err != nil {
		return nil, err
	}
	if files == nil {
		files = []string{}
	}
	return files, nil
}

func (s *service) ReadFile(ctx context.Context, name, file string) (dto.SkillFile, error) {
	if err := s.CheckFile(ctx, name, file); err != nil {
		return dto.SkillFile{}, err
	}
	file, _ = RelativePath(file)
	data, err := s.files.WithDirectory(s.runtime.Root()).Read(filepath.Join(name, file))
	if os.IsNotExist(err) {
		return dto.SkillFile{}, apperrors.New(apperrors.NotFound, "file not found")
	}
	if err != nil {
		return dto.SkillFile{}, err
	}
	return dto.SkillFile{File: file, Content: string(data)}, nil
}

func (s *service) WriteFile(ctx context.Context, name, file, content string) error {
	if err := s.CheckWrite(ctx); err != nil {
		return err
	}
	if err := s.CheckFile(ctx, name, file); err != nil {
		return err
	}
	file, _ = RelativePath(file)
	dir := name
	if err := s.files.Stat(dir); os.IsNotExist(err) {
		return apperrors.New(apperrors.NotFound, "skill not found")
	}
	fullPath := filepath.Join(dir, file)
	if err := s.files.Mkdir(filepath.Dir(fullPath)); err != nil {
		return err
	}
	return s.files.Write(fullPath, []byte(content))
}

func (s *service) CreateDir(ctx context.Context, name, dir string) (string, error) {
	if err := s.CheckWrite(ctx); err != nil {
		return "", err
	}
	if err := s.CheckFile(ctx, name, dir); err != nil {
		return "", err
	}
	dir, _ = RelativePath(dir)
	root := name
	if err := s.files.Stat(root); os.IsNotExist(err) {
		return "", apperrors.New(apperrors.NotFound, "skill not found")
	}
	if err := s.files.Mkdir(filepath.Join(root, dir)); err != nil {
		return "", err
	}
	return dir, nil
}

func (s *service) DeletePath(ctx context.Context, name, file string) (string, error) {
	if err := s.CheckWrite(ctx); err != nil {
		return "", err
	}
	if err := s.CheckFile(ctx, name, file); err != nil {
		return "", err
	}
	file, _ = RelativePath(file)
	fullPath := filepath.Join(name, file)
	if err := s.files.Stat(fullPath); os.IsNotExist(err) {
		return "", apperrors.New(apperrors.NotFound, "not found")
	}
	if err := s.files.Remove(fullPath); err != nil {
		return "", err
	}
	return file, nil
}

func (s *service) Upload(ctx context.Context, in dto.SkillUpload) (dto.SkillInstalled, error) {
	if err := s.CheckWrite(ctx); err != nil {
		return dto.SkillInstalled{}, err
	}
	zr, err := zip.NewReader(in.Data)
	if err != nil {
		return dto.SkillInstalled{}, apperrors.New(apperrors.Invalid, err.Error())
	}
	// entries carry UTF-8-decoded names (GBK 包也能读) and exclude archiver junk.
	entriesAll := zip.Entries(zr)
	if err := zip.CheckMethods(entriesAll); err != nil {
		return dto.SkillInstalled{}, apperrors.New(apperrors.Invalid, err.Error())
	}

	// locate the shallowest SKILL.md → its directory is the skill root inside the zip.
	var skillMD *zip.Entry
	for i := range entriesAll {
		e := &entriesAll[i]
		if path.Base(e.Name) != "SKILL.md" {
			continue
		}
		if skillMD == nil || strings.Count(e.Name, "/") < strings.Count(skillMD.Name, "/") {
			skillMD = e
		}
	}
	if skillMD == nil {
		return dto.SkillInstalled{}, apperrors.New(apperrors.Invalid, "压缩包内未找到 SKILL.md")
	}
	root := path.Dir(skillMD.Name) // "." when SKILL.md is at the zip root
	prefix := ""
	if root != "." {
		prefix = root + "/"
	}

	// derive + validate the skill name from the SKILL.md frontmatter.
	md, err := zip.ReadEntry(skillMD.File)
	if err != nil {
		return dto.SkillInstalled{}, apperrors.New(apperrors.Invalid, "读取 SKILL.md 失败："+err.Error())
	}
	name := skillNameFromFrontmatter(md)
	if name == "" && prefix != "" {
		name = path.Base(strings.TrimSuffix(prefix, "/"))
	}
	if name == "" {
		base := path.Base(filepath.ToSlash(in.Filename))
		name = strings.TrimSuffix(base, path.Ext(base))
	}
	if !ValidName(name) {
		return dto.SkillInstalled{}, apperrors.New(apperrors.Invalid, "skill 名称无效（取自 SKILL.md 的 name 字段）："+name+
			"（≤64 字符，字母开头，只能用小写字母/数字/连字符或中文等非 ASCII 字母，不能有空格、点、路径分隔符）")
	}

	skillPath := name
	overwrite := in.Overwrite
	if err := s.files.Stat(skillPath); err == nil && !overwrite {
		return dto.SkillInstalled{}, apperrors.New(apperrors.Conflict, "skill 已存在："+name+"（如需覆盖请确认后重试）")
	}

	// Skill-specific path rules are enforced before passing files to storage.
	for _, entry := range entriesAll {
		if prefix != "" && !strings.HasPrefix(entry.Name, prefix) {
			continue
		}
		rel := strings.TrimPrefix(entry.Name, prefix)
		if rel == "" {
			continue
		}
		if _, msg := RelativePath(rel); msg != "" {
			return dto.SkillInstalled{}, apperrors.New(apperrors.Invalid, "压缩包含非法路径 "+entry.Name+"："+msg)
		}
	}
	count, err := s.files.Install(name, prefix, entriesAll, overwrite)
	if err != nil {
		return dto.SkillInstalled{}, err
	}
	return dto.SkillInstalled{Name: name, Files: count}, nil
}

func (s *service) skillStats() ([]dto.SkillStat, error) {
	out, err := s.statistics.SkillStats()
	if err != nil {
		return nil, err
	}
	archived, err := s.archives.ArchivedTaskAggregates()
	if err != nil {
		return nil, err
	}
	return mergeArchivedSkillStats(out, archived, false), nil
}

func mergeAgentKeys(current, incoming []string) []string {
	seen := make(map[string]bool, len(current)+len(incoming))
	out := make([]string, 0, len(current)+len(incoming))
	for _, group := range [][]string{current, incoming} {
		for _, key := range group {
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, key)
		}
	}
	return out
}

func mergeArchivedSkillStats(live []dto.SkillStat, archived []db.TaskArchiveAggregate, missing bool) []dto.SkillStat {
	byName := make(map[string]dto.SkillStat, len(live))
	for _, current := range live {
		byName[current.Skill] = current
	}
	for _, aggregate := range archived {
		coldStats := aggregate.SkillStats
		if missing {
			coldStats = aggregate.MissingSkillStats
		} else if len(coldStats) == 0 {
			// Format v1 initially retained only the call-count map. Preserve those
			// summaries even though agent and timestamp dimensions are unavailable.
			for skill, calls := range aggregate.Skills {
				coldStats = append(coldStats, dto.SkillStat{Skill: skill, Calls: calls, Tasks: 1})
			}
		}
		for _, cold := range coldStats {
			current := byName[cold.Skill]
			current.Skill = cold.Skill
			current.Calls += cold.Calls
			current.Tasks += cold.Tasks
			current.Agents = mergeAgentKeys(current.Agents, cold.Agents)
			if cold.LastUsed != nil && (current.LastUsed == nil || cold.LastUsed.After(*current.LastUsed)) {
				current.LastUsed = cold.LastUsed
			}
			byName[cold.Skill] = current
		}
	}
	out := make([]dto.SkillStat, 0, len(byName))
	for _, current := range byName {
		out = append(out, current)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Calls != out[j].Calls {
			return out[i].Calls > out[j].Calls
		}
		return out[i].Skill < out[j].Skill
	})
	return out
}
