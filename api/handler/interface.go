// Package handler defines HTTP handler contracts used by the router.
package handler

import "net/http"

// ChatHandler is the HTTP boundary for chat routes.
type ChatHandler interface {
	SearchMentions(http.ResponseWriter, *http.Request)
	Send(http.ResponseWriter, *http.Request)
	Upload(http.ResponseWriter, *http.Request)
	Status(http.ResponseWriter, *http.Request)
	Stop(http.ResponseWriter, *http.Request)
}

// SideRequestHandler is the HTTP boundary for side-question routes.
type SideRequestHandler interface {
	Conversation(http.ResponseWriter, *http.Request)
	Main(http.ResponseWriter, *http.Request)
	Worker(http.ResponseWriter, *http.Request)
	Events(http.ResponseWriter, *http.Request)
	Cancel(http.ResponseWriter, *http.Request)
}

// ConversationHandler is the HTTP boundary for chat-thread routes.
type ConversationHandler interface {
	List(http.ResponseWriter, *http.Request)
	Create(http.ResponseWriter, *http.Request)
	DeleteBatch(http.ResponseWriter, *http.Request)
	Rename(http.ResponseWriter, *http.Request)
	UpdateProfile(http.ResponseWriter, *http.Request)
	Delete(http.ResponseWriter, *http.Request)
	Messages(http.ResponseWriter, *http.Request)
	Send(http.ResponseWriter, *http.Request)
	Stop(http.ResponseWriter, *http.Request)
	Detail(http.ResponseWriter, *http.Request)
}

// SkillHandler exposes the filesystem skill HTTP endpoints.
type SkillHandler interface {
	GitStatus(http.ResponseWriter, *http.Request)
	GitSync(http.ResponseWriter, *http.Request)
	List(http.ResponseWriter, *http.Request)
	Create(http.ResponseWriter, *http.Request)
	Upload(http.ResponseWriter, *http.Request)
	Delete(http.ResponseWriter, *http.Request)
	Missing(http.ResponseWriter, *http.Request)
	Usage(http.ResponseWriter, *http.Request)
	UpdateMeta(http.ResponseWriter, *http.Request)
	CreateDir(http.ResponseWriter, *http.Request)
	ListFiles(http.ResponseWriter, *http.Request)
	ReadFile(http.ResponseWriter, *http.Request)
	WriteFile(http.ResponseWriter, *http.Request)
	DeletePath(http.ResponseWriter, *http.Request)
}
