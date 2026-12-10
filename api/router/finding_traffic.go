package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler"
)

func registerFindingTraffic(mux *http.ServeMux, h handler.ExplorationHandler) {
	base := "/api/exploration/findings/{id}/traffic"
	mux.HandleFunc("GET "+base, h.FindingTraffic)
	mux.HandleFunc("POST "+base, h.BindFindingTraffic)
	mux.HandleFunc("PATCH "+base+"/{binding_id}", h.EditFindingTraffic)
	mux.HandleFunc("DELETE "+base+"/{binding_id}", h.EditFindingTraffic)
	mux.HandleFunc("PUT "+base+"/order", h.EditFindingTraffic)
	mux.HandleFunc("GET "+base+"/{binding_id}", h.FindingTrafficDetail)
	mux.HandleFunc("GET "+base+"/{binding_id}/body", h.FindingTrafficBody)
}
