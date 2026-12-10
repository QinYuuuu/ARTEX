package router

import "net/http"

// sideRequestHandler is the HTTP boundary required by this route group.
type sideRequestHandler interface {
	Conversation(http.ResponseWriter, *http.Request)
	Main(http.ResponseWriter, *http.Request)
	Worker(http.ResponseWriter, *http.Request)
	Events(http.ResponseWriter, *http.Request)
	Cancel(http.ResponseWriter, *http.Request)
}

func registerSideRoutes(mux *http.ServeMux, h sideRequestHandler) {
	mux.HandleFunc("GET /api/conversations/{id}/side-questions", h.Conversation)
	mux.HandleFunc("POST /api/conversations/{id}/side-questions", h.Conversation)
	mux.HandleFunc("DELETE /api/conversations/{id}/side-questions", h.Conversation)

	mux.HandleFunc("GET /api/tasks/{id}/chat/side-questions", h.Main)
	mux.HandleFunc("POST /api/tasks/{id}/chat/side-questions", h.Main)
	mux.HandleFunc("DELETE /api/tasks/{id}/chat/side-questions", h.Main)

	mux.HandleFunc("GET /api/tasks/{id}/intents/{iid}/side-questions", h.Worker)
	mux.HandleFunc("POST /api/tasks/{id}/intents/{iid}/side-questions", h.Worker)
	mux.HandleFunc("DELETE /api/tasks/{id}/intents/{iid}/side-questions", h.Worker)

	mux.HandleFunc("GET /api/side-questions/{requestID}/events", h.Events)
	mux.HandleFunc("POST /api/side-questions/{requestID}/cancel", h.Cancel)
}
