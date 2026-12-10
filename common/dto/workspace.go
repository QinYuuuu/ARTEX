package dto

type WorkspaceEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Dir   bool   `json:"dir"`
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"` // Unix milliseconds.
}

type WorkspaceList struct {
	Path    string           `json:"path"`
	Entries []WorkspaceEntry `json:"entries"`
}

type WorkspaceRead struct {
	Path     string  `json:"path"`
	Size     int64   `json:"size"`
	Binary   bool    `json:"binary"`
	TooLarge bool    `json:"too_large,omitempty"`
	Content  *string `json:"content,omitempty"`
}

// WorkspaceDownload is a validated file location for HTTP file serving.
type WorkspaceDownload struct {
	Path string
	Name string
}

// WorkspaceUploadFile references a temporary file owned by the request decoder.
type WorkspaceUploadFile struct {
	Name     string
	TempPath string
}
