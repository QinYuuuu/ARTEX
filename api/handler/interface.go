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
