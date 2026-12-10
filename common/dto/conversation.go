package dto

import "time"

// Conversation is the public value of a chat thread; it contains no runtime handles.
type Conversation struct {
	ID           int64      `json:"id"`
	AgentKey     string     `json:"agent_key"`
	Title        string     `json:"title"`
	LLMProfileID *int64     `json:"llm_profile_id,omitempty"`
	Pinned       bool       `json:"pinned"`
	PinnedAt     *time.Time `json:"pinned_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

type ConversationListItem struct {
	Conversation
	Running bool `json:"running"`
}

type ConversationCreate struct {
	AgentKey, Title string
	LLMProfileID    *int64
}

type ConversationPatch struct {
	Title  *string
	Pinned *bool
}

type ConversationDeleteItem struct {
	ID    int64  `json:"id"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

type ConversationMessageQuery struct {
	Since  *int64
	Before int64
	Limit  int
}

type ConversationMessages struct {
	Items   []Activity `json:"items"`
	Cursor  int64      `json:"cursor"`
	Running bool       `json:"running"`
	HasMore bool       `json:"hasMore"`
}
