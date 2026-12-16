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

// ChatSubmission keeps expanded mentions out of the human transcript.
type ChatSubmission struct {
	Input        ChatInput
	AgentMessage string
	Fallback     ChatFallback
}

// ChatFallback describes the synchronous action if no main agent is available.
type ChatFallback struct {
	Action ChatFallbackAction
	Text   string
}

type ChatFallbackAction uint8

const (
	ChatSummary ChatFallbackAction = iota
	ChatAddIntent
	ChatAddHint
)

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
