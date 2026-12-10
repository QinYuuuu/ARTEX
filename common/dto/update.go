package dto

type UpdateProgress struct {
	Phase   string `json:"phase"`
	Percent int    `json:"percent"`
	Message string `json:"message"`
	Version string `json:"version,omitempty"`
	Error   string `json:"error,omitempty"`
}

type UpdateStream struct {
	ID      uint64
	Current UpdateProgress
}

type UpdateBootState struct {
	Detail     string
	RolledBack bool
}

type UpdateEnvironment struct {
	OS        string
	Arch      string
	InDocker  bool
	HasBackup bool
}

type UpdateApplyResult struct {
	OK     bool   `json:"ok"`
	Target string `json:"target"`
}
