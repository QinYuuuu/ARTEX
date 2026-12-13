package db

// UsageStore appends invocation metadata. StatisticsStore reads the aggregates.
type UsageStore interface {
	InsertSkillUsage(*SkillUsage) error
	InsertToolUsage(*ToolUsage) error
}

type usageStore struct{ db *DB }

func NewUsageStore() UsageStore { return NewUsageStoreWithDB(GetDB()) }

func NewUsageStoreWithDB(pg *DB) UsageStore {
	if pg == nil {
		return nil
	}
	return &usageStore{db: pg}
}
