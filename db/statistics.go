package db

// StatisticsStore reads aggregates from the live ledgers. It does not merge
// archived task summaries or apply report presentation rules.
type StatisticsStore interface {
	UsageByProfile() ([]ProfileUsage, error)
	UsageDaily(days int) ([]ProfileDayUsage, error)
	SkillStats() ([]SkillStat, error)
	SkillCallsByTask(taskID int64) ([]SkillStat, error)
	MissingSkillStats() ([]SkillStat, error)
	ToolUsageCounts() (map[string]int, error)
	FindingStats() (*FindingStats, error)
}

type statisticsStoreImpl struct{ db *DB }

var _ StatisticsStore = (*statisticsStoreImpl)(nil)

// NewStatisticsStore borrows the initialized shared connection.
func NewStatisticsStore() StatisticsStore {
	return NewStatisticsStoreWithDB(GetDB())
}

// NewStatisticsStoreWithDB borrows the application's existing connection.
func NewStatisticsStoreWithDB(db *DB) StatisticsStore { return &statisticsStoreImpl{db: db} }

func (s *statisticsStoreImpl) initialized() error {
	if s.db == nil || s.db.Core == nil {
		return ErrDBUninitialized
	}
	return nil
}
