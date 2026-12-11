// Package tokens implements the token report HTTP protocol.
package tokens

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/component"
	tokencomponent "github.com/Autumn-27/artex/component/tokens"
	"github.com/Autumn-27/artex/config"
)

type Handler struct{ tokens component.Tokens }

func New(cfg *config.Config) (*Handler, error) {
	service, err := tokencomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{tokens: service}, nil
}

func days(r *http.Request, fallback int) int {
	n, err := strconv.Atoi(r.URL.Query().Get("days"))
	if err != nil {
		return fallback
	}
	return n
}

func respond(w http.ResponseWriter, out any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (h *Handler) Daily(w http.ResponseWriter, r *http.Request) {
	out, err := h.tokens.Daily(r.Context(), days(r, 30))
	respond(w, out, err)
}
func (h *Handler) Conversations(w http.ResponseWriter, r *http.Request) {
	out, err := h.tokens.Conversations(r.Context())
	respond(w, out, err)
}
func (h *Handler) Usage(w http.ResponseWriter, r *http.Request) {
	out, err := h.tokens.Usage(r.Context(), days(r, 365))
	respond(w, out, err)
}
