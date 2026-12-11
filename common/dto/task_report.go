package dto

// TaskReportSource identifies the selected task without exposing its runtime
// handle, database connection, or derived execution status.
type TaskReportSource struct {
	Description   string
	Goal          string
	ExplorationID int64
}
