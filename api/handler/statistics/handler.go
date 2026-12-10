package statistics

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/statisticsquery"
	"github.com/Autumn-27/artex/config"
)

type Handler struct{ queries component.StatisticsQuery }

func New(cfg *config.Config) (*Handler, error) {
	s, err := statisticsquery.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{queries: s}, nil
}
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	var app *apperrors.Error
	if errors.As(err, &app) {
		switch app.Kind {
		case apperrors.Invalid:
			status = http.StatusBadRequest
		case apperrors.NotFound:
			status = http.StatusNotFound
		case apperrors.Conflict:
			status = http.StatusConflict
		case apperrors.Unavailable:
			status = http.StatusServiceUnavailable
		}
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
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
func (h *Handler) Usage(w http.ResponseWriter, r *http.Request) {
	out, err := h.queries.Usage(r.Context(), atoiDefault(r.URL.Query().Get("days"), 365))
	respond(w, 200, out, err)
}
