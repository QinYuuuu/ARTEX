package exploration

import (
	"context"
	"sort"

	"github.com/Autumn-27/artex/common/dto"
)

func (s *service) FindingStats(ctx context.Context) (*dto.FindingStats, error) {
	if err := s.FindingsReady(ctx); err != nil {
		return nil, err
	}
	st, err := s.statistics.FindingStats()
	if err != nil {
		return nil, err
	}
	archived, err := s.archives.ArchivedTaskAggregates()
	if err != nil {
		return nil, err
	}
	vulnclasses := make(map[string]bool, len(st.VulnClasses))
	for _, vulnclass := range st.VulnClasses {
		vulnclasses[vulnclass] = true
	}
	for _, aggregate := range archived {
		cold := aggregate.FindingStats
		st.Total += cold.Total
		st.Pending += cold.Pending
		st.Critical += cold.Critical
		st.High += cold.High
		st.Medium += cold.Medium
		st.Low += cold.Low
		for _, vulnclass := range cold.VulnClasses {
			if vulnclass != "" {
				vulnclasses[vulnclass] = true
			}
		}
	}
	st.VulnClasses = st.VulnClasses[:0]
	for vulnclass := range vulnclasses {
		st.VulnClasses = append(st.VulnClasses, vulnclass)
	}
	sort.Strings(st.VulnClasses)
	out := &dto.FindingStats{Total: st.Total, Pending: st.Pending, Critical: st.Critical, High: st.High, Medium: st.Medium, Low: st.Low, VulnClasses: st.VulnClasses}
	if st.Tasks != nil {
		out.Tasks = make([]dto.FindingTaskOption, 0, len(st.Tasks))
	}
	for _, task := range st.Tasks {
		out.Tasks = append(out.Tasks, dto.FindingTaskOption(task))
	}
	return out, nil
}
