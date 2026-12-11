package db

// ActivityStore queries tool execution history and statistics from the activity table.
// It borrows the existing database pool.
type ActivityStore interface {
	ListCommands(*int64, string, int, int) ([]CommandRecord, int, error)
	ToolStats(*int64, string) ([]ToolStat, error)
}
type activityStore struct{ db *DB }

// NewActivityStore borrows the initialized shared connection.
func NewActivityStore() ActivityStore { return GetDB().Activities() }

func (d *DB) Activities() ActivityStore {
	if d == nil {
		return nil
	}
	return &activityStore{db: d}
}
func (s *activityStore) ListCommands(id *int64, q string, page, size int) ([]CommandRecord, int, error) {
	return s.db.ListCommands(id, q, page, size)
}
func (s *activityStore) ToolStats(id *int64, q string) ([]ToolStat, error) {
	return s.db.ToolStats(id, q)
}
