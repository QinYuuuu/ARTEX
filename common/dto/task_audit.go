package dto

// TaskAuditEntry is one recorded tool call. TS is Unix time in seconds.
type TaskAuditEntry struct {
	TS      int64  `json:"ts"`
	Tool    string `json:"tool"`
	Action  string `json:"action"`
	Reason  string `json:"reason,omitempty"`
	Command string `json:"command,omitempty"`
}

type TaskAudit struct {
	Entries      []TaskAuditEntry `json:"entries"`
	Attributions map[string]int   `json:"attributions"`
}
