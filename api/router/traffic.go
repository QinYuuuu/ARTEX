package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler/traffic"
)

func registerTrafficRoutes(mux *http.ServeMux, h *traffic.Handler) {
	mux.HandleFunc("GET /api/traffic", h.List)
	mux.HandleFunc("GET /api/traffic/hosts", h.Hosts)
	mux.HandleFunc("DELETE /api/traffic", h.DeleteHost)
	mux.HandleFunc("DELETE /api/traffic/hosts", h.DeleteHosts)
	mux.HandleFunc("DELETE /api/traffic/all", h.DeleteAll)
	mux.HandleFunc("GET /api/traffic/exchange", h.Exchange)
	mux.HandleFunc("GET /api/traffic/blob", h.Blob)
}
