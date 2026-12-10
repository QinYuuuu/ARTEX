package router

import (
	"net/http"

	"github.com/Autumn-27/artex/internal/compat/legacyhttp"
)

func registerFindingTraffic(mux *http.ServeMux, h legacyhttp.Handlers) {
	base := "/api/exploration/findings/{id}/traffic"
	mux.HandleFunc("GET "+base, h.GetFindingTraffic)
	mux.HandleFunc("POST "+base, h.BindFindingTraffic)
	mux.HandleFunc("PATCH "+base+"/{binding_id}", h.EditFindingTraffic)
	mux.HandleFunc("DELETE "+base+"/{binding_id}", h.EditFindingTraffic)
	mux.HandleFunc("PUT "+base+"/order", h.EditFindingTraffic)
	mux.HandleFunc("GET "+base+"/{binding_id}", h.GetFindingTrafficDetail)
	mux.HandleFunc("GET "+base+"/{binding_id}/body", h.GetFindingTrafficBody)
}
