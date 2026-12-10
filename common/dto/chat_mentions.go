package dto

type ChatMentionSearch struct {
	Kind   string
	Query  string
	Cursor string
}

// ChatMention is a search result; record details are read again when sent.
type ChatMention struct {
	Kind        string `json:"kind"`
	ID          int64  `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

type ChatMentionPage struct {
	Items      []ChatMention `json:"items"`
	NextCursor string        `json:"next_cursor,omitempty"`
}
