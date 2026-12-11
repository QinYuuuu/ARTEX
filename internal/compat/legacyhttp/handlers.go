// Package legacyhttp bridges the HTTP handlers that still belong to server.
// It contains no route patterns, business rules, or shared mutable state.
// Remove each field as its handler migrates to api/handler; remove this package
// once router can construct all handlers directly.
package legacyhttp

import "net/http"

// Handlers holds bound legacy HTTP methods without exposing Server or Manager.
// This is a migration adapter, not a dependency container for new handlers.
type Handlers struct {
	Health               http.HandlerFunc
	Stats                http.HandlerFunc
	PgListTaskCategories http.HandlerFunc
	PgCreateTaskCategory http.HandlerFunc
	PgRenameTaskCategory http.HandlerFunc
	PgDeleteTaskCategory http.HandlerFunc
	PgListTaskTemplates  http.HandlerFunc
	PgCreateTaskTemplate http.HandlerFunc
	PgUpdateTaskTemplate http.HandlerFunc
	PgDeleteTaskTemplate http.HandlerFunc
	SetActive            http.HandlerFunc
	TokenDailyStats      http.HandlerFunc
	ConversationTokens   http.HandlerFunc
	GetAudit             http.HandlerFunc
	Gc                   http.HandlerFunc
	GetReport            http.HandlerFunc
	WebUI                http.Handler
}
