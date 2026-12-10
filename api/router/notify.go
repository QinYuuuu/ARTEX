package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler/notify"
)

func registerNotifyRoutes(mux *http.ServeMux, h *notify.Handler) {
	mux.HandleFunc("GET /api/notify/meta", h.Meta)
	mux.HandleFunc("GET /api/notify/channels", h.ListChannels)
	mux.HandleFunc("POST /api/notify/channels", h.CreateChannel)
	mux.HandleFunc("PATCH /api/notify/channels/{id}", h.UpdateChannel)
	mux.HandleFunc("DELETE /api/notify/channels/{id}", h.DeleteChannel)
	mux.HandleFunc("POST /api/notify/channels/{id}/test", h.TestChannel)
	mux.HandleFunc("GET /api/notify/deliveries", h.ListDeliveries)
	mux.HandleFunc("POST /api/notify/deliveries/{id}/retry", h.RetryDelivery)
}
