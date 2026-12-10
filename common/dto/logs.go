package dto

type LogLine struct {
	Seq   int64  `json:"seq"`
	DBID  int64  `json:"db_id,omitempty"` // server_logs.id; 0 for pre-persistence entries
	TS    string `json:"ts"`
	Level string `json:"level"` // info | warn | error
	Tag   string `json:"tag"`   // the leading [tag] (pg / planner / activity / …), if any
	Text  string `json:"text"`
}

type LogPage struct {
	Items  []LogLine `json:"items"`
	Cursor int64     `json:"cursor"`
}

type LogHistory struct {
	Items   []LogLine `json:"items"`
	HasMore bool      `json:"has_more"`
}

// LogStream identifies a runtime-owned subscription; it contains no channels or cancellation functions.
type LogStream struct {
	ID     uint64
	Items  []LogLine
	Cursor int64
}
