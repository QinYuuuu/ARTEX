package dto

import "time"

type CommandRecord struct {
	ID        int64     `json:"id"`
	ExpID     int64     `json:"exploration_id"`
	Worker    string    `json:"worker"`
	Tool      string    `json:"tool"`
	Command   string    `json:"command"`
	Output    string    `json:"output"`
	IsError   bool      `json:"is_error"`
	CreatedAt time.Time `json:"created_at"`
}

type ToolStat struct {
	Tool   string `json:"tool"`
	Total  int    `json:"total"`
	Errors int    `json:"errors"`
}

type CommandFilter struct {
	ExplorationID *int64
	Query         string
	Page          int
	Size          int
}

type CommandPage struct {
	Commands []CommandRecord `json:"commands"`
	Total    int             `json:"total"`
}

type UsageReport struct {
	ByProfile []ProfileUsage    `json:"by_profile"`
	Daily     []ProfileDayUsage `json:"daily"`
}
