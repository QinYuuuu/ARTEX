package db

// CommandStore borrows the existing pool for read-only execution history.
type CommandStore interface {
	ListCommands(*int64, string, int, int) ([]CommandRecord, int, error)
	ToolStats(*int64, string) ([]ToolStat, error)
}
type commandStore struct{ db *DB }

func (d *DB) Commands() CommandStore {
	if d == nil {
		return nil
	}
	return &commandStore{db: d}
}
func (s *commandStore) ListCommands(id *int64, q string, page, size int) ([]CommandRecord, int, error) {
	return s.db.ListCommands(id, q, page, size)
}
func (s *commandStore) ToolStats(id *int64, q string) ([]ToolStat, error) {
	return s.db.ToolStats(id, q)
}
