package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler"
)

func registerCompanyRoutes(mux *http.ServeMux, h handler.CompanyHandler) {
	mux.HandleFunc("GET /api/companies", h.List)
	mux.HandleFunc("POST /api/companies", h.Create)
	mux.HandleFunc("GET /api/companies/{id}", h.Get)
	mux.HandleFunc("DELETE /api/companies/{id}", h.Delete)
	mux.HandleFunc("POST /api/companies/{id}/scope", h.UpdateScope)
	mux.HandleFunc("POST /api/companies/reattribute", h.Reattribute)
}
