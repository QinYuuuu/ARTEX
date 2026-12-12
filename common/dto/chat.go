package dto

// ChatAttachment describes an uploaded file in a task or conversation workspace.
type ChatAttachment struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Size int64  `json:"size"`
	Abs  string `json:"abs,omitempty"`
}

type ChatInput struct {
	Message     string
	Attachments []ChatAttachment
	Seg         *int
}

type ChatResult struct {
	Accepted bool
	Reply    string
	Mode     string
}

// ChatUploadTarget keeps a task operation admitted until FinishUpload is called.
// The operation itself and its synchronization remain with the runtime owner.
type ChatUploadTarget struct {
	Directory   string
	TaskKey     string
	OperationID string
}

// ChatUploadFile refers to a temporary file owned by the HTTP request decoder.
type ChatUploadFile struct {
	Name     string
	Size     int64
	TempPath string
}
