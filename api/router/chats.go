package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler"
)

func registerChatRoutes(mux *http.ServeMux, h handler.ChatHandler) {
	mux.HandleFunc("GET /api/chat/mentions", h.SearchMentions)
	mux.HandleFunc("POST /api/chat", h.Send)
	mux.HandleFunc("POST /api/chat/upload", h.Upload)
	registerTaskChatRoutes(mux, h)

}
