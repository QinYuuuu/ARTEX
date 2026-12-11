package statistics

import (
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/api/httpbase"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/statistics"
	"github.com/Autumn-27/artex/config"
)

type Handler struct{ queries component.Statistics }

func New(cfg *config.Config) (*Handler, error) {
	s, err := statistics.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{queries: s}, nil
}
func writeJSON(w http.ResponseWriter, status int, value any) {
	httpbase.WriteJSON(w, status, value)
}

func writeError(w http.ResponseWriter, err error) {
	httpbase.WriteError(w, err, apperrors.Invalid, apperrors.NotFound, apperrors.Conflict, apperrors.Unavailable)
}

func respond(w http.ResponseWriter, code int, value any, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, code, value)
}

func commandFilter(r *http.Request) dto.CommandFilter {
	q := r.URL.Query()
	in := dto.CommandFilter{Query: q.Get("q"), Page: atoiDefault(q.Get("page"), 0), Size: atoiDefault(q.Get("size"), 50)}
	if n, err := strconv.ParseInt(q.Get("task"), 10, 64); err == nil {
		in.ExplorationID = &n
	}
	return in
}
func atoiDefault(s string, fallback int) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return fallback
	}
	return n
}
func (h *Handler) Commands(w http.ResponseWriter, r *http.Request) {
	out, err := h.queries.Commands(r.Context(), commandFilter(r))
	respond(w, 200, out, err)
}
func (h *Handler) Tools(w http.ResponseWriter, r *http.Request) {
	out, err := h.queries.Tools(r.Context(), commandFilter(r))
	respond(w, 200, map[string]any{"stats": out}, err)
}
