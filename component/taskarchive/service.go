package taskarchive

import (
	"errors"
	"io"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/db"
)

type service struct {
	store db.TaskArchiveStore
}

var _ component.TaskArchive = (*service)(nil)

// New borrows the existing database and constructs the archive Store locally.
func New(database *db.DB) component.TaskArchive {
	return &service{store: db.NewTaskArchiveStoreWithDB(database)}
}

// SnapshotTaskArchiveWithLLMRecords writes the heavyweight LLM history directly
// to the supplied writer, keeping it out of the in-memory manifest.
func (s *service) SnapshotTaskArchiveWithLLMRecords(taskID int64, llmRecords io.Writer) (*dto.TaskArchiveSnapshot, error) {
	if llmRecords == nil {
		return nil, errors.New("nil LLM record archive writer")
	}
	data, err := s.readTaskArchive(taskID, llmRecords)
	if err != nil {
		return nil, err
	}
	snapshot := &dto.TaskArchiveSnapshot{Tables: data.Tables}
	snapshot.DataCounts = dto.TaskArchiveDataCounts{
		LLMRecords:               data.LLMRecordCount,
		Tasks:                    int64(len(snapshot.Tables.Tasks)),
		Explorations:             int64(len(snapshot.Tables.Explorations)),
		ExplorationNodes:         int64(len(snapshot.Tables.ExplorationNodes)),
		ExplorationEdges:         int64(len(snapshot.Tables.ExplorationEdges)),
		ExplorationAnchors:       int64(len(snapshot.Tables.ExplorationAnchors)),
		TaskConstraints:          int64(len(snapshot.Tables.TaskConstraints)),
		Activity:                 int64(len(snapshot.Tables.Activity)),
		TaskRelations:            int64(len(snapshot.Tables.TaskRelations)),
		TaskAssetLinks:           int64(len(snapshot.Tables.TaskAssetLinks)),
		TaskLLMProfiles:          int64(len(snapshot.Tables.TaskLLMProfiles)),
		TaskScope:                int64(len(snapshot.Tables.TaskScope)),
		Findings:                 int64(len(snapshot.Tables.Findings)),
		FindingTrafficBindings:   int64(len(snapshot.Tables.FindingTrafficBindings)),
		TrafficEvidenceSnapshots: int64(len(snapshot.Tables.TrafficEvidenceSnapshots)),
		LLMUsage:                 int64(len(snapshot.Tables.LLMUsage)),
		SkillUsage:               int64(len(snapshot.Tables.SkillUsage)),
		ToolUsage:                int64(len(snapshot.Tables.ToolUsage)),
		InterceptPending:         int64(len(snapshot.Tables.InterceptPending)),
		SideQuestionSessions:     int64(len(snapshot.Tables.SideQuestionSessions)),
		SideQuestionRequests:     int64(len(snapshot.Tables.SideQuestionRequests)),
		Assets:                   int64(len(snapshot.Tables.Assets)),
	}
	path := dto.TaskArchiveLLMRecordsPath
	snapshot.StreamedTables.LLMRecords = &path
	snapshot.AggregateStats = s.archiveStatistics(data)
	hosts := archiveHosts(snapshot.Tables.Assets)
	snapshot.FormatVersion = dto.TaskArchiveFormatVersion
	snapshot.CreatedAt = time.Now().UTC()
	snapshot.TaskID, snapshot.ExplorationID = data.TaskID, data.ExplorationID
	snapshot.SourceTaskIDs = data.SourceTaskIDs
	snapshot.Hosts, snapshot.ExclusiveHosts = hosts, data.ExclusiveHosts
	snapshot.ExclusiveAssetIDs = data.ExclusiveAssetIDs
	return snapshot, nil
}

func archiveHosts(rows []dto.TaskArchiveAsset) []string {
	allHosts := map[string]struct{}{}
	for _, row := range rows {
		for _, value := range []*string{row.Domain, row.IP} {
			if value != nil && strings.TrimSpace(*value) != "" {
				allHosts[strings.ToLower(strings.TrimSpace(*value))] = struct{}{}
			}
		}
		if row.URL != nil {
			if parsed, err := url.Parse(*row.URL); err == nil && parsed.Hostname() != "" {
				allHosts[strings.ToLower(parsed.Hostname())] = struct{}{}
			}
		}
	}
	hosts := make([]string, 0, len(allHosts))
	for host := range allHosts {
		hosts = append(hosts, host)
	}
	sort.Strings(hosts)
	return hosts
}

// archiveStatistics assembles manifest summaries from the atomic Store result.
func (s *service) archiveStatistics(data *db.TaskArchiveData) dto.TaskArchiveAggregateStats {
	tokens := data.TokenStatistics
	skillStats, missingSkills := data.SkillStatistics, data.MissingSkillStatistics
	toolCounts, findingStats := data.ToolCounts, data.FindingStatistics
	skills := make(map[string]int, len(skillStats))
	for _, skill := range skillStats {
		skills[skill.Skill] = skill.Calls
	}
	tools := make(map[string]int64, len(toolCounts))
	for _, tool := range toolCounts {
		tools[tool.Name] = tool.Count
	}
	findings := make(map[string]int64, len(findingStats.Counts))
	for _, finding := range findingStats.Counts {
		findings[finding.Name] = finding.Count
	}
	return dto.TaskArchiveAggregateStats{
		Tokens:            tokens.Totals,
		TokenProfiles:     archiveArray(tokens.Profiles),
		TokenDaily:        archiveArray(tokens.Daily),
		Skills:            skills,
		SkillStats:        archiveArray(skillStats),
		MissingSkillStats: archiveArray(missingSkills),
		Tools:             tools,
		Findings:          findings,
		FindingStats: dto.TaskArchiveFindingStats{
			Total: findingStats.Summary.Total, Pending: findingStats.Summary.Pending,
			Critical: findingStats.Summary.Critical, High: findingStats.Summary.High,
			Medium: findingStats.Summary.Medium, Low: findingStats.Summary.Low,
			VulnClasses: archiveArray(findingStats.Summary.VulnClasses),
		},
	}
}

func archiveArray[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}
