// Package asset implements the asset HTTP protocol.
package asset

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	assetcomponent "github.com/Autumn-27/artex/component/asset"
	"github.com/Autumn-27/artex/config"
)

type Handler struct{ assets component.Asset }

func New(cfg *config.Config) (*Handler, error) {
	service, err := assetcomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{assets: service}, nil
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
		case apperrors.Unavailable:
			status = http.StatusServiceUnavailable
		}
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func (h *Handler) decode(w http.ResponseWriter, r *http.Request, value any) bool {
	// Retain the availability check before JSON parsing and the original
	// single-value decoder without introducing a new request size limit.
	if err := h.assets.Ready(r.Context()); err != nil {
		writeError(w, err)
		return false
	}
	if err := json.NewDecoder(r.Body).Decode(value); err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, "invalid JSON: "+err.Error()))
		return false
	}
	return true
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	companyID, _ := strconv.ParseInt(q.Get("company_id"), 10, 64)
	taskID, _ := strconv.ParseInt(q.Get("task_id"), 10, 64)
	out, err := h.assets.List(r.Context(), dto.AssetQuery{
		Type: q.Get("type"), DSL: q.Get("dsl"), CompanyID: companyID,
		TaskID: taskID, Limit: limit, Offset: offset,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) Counts(w http.ResponseWriter, r *http.Request) {
	taskID, _ := strconv.ParseInt(r.URL.Query().Get("task_id"), 10, 64)
	out, err := h.assets.Counts(r.Context(), taskID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) Insert(w http.ResponseWriter, r *http.Request) {
	var in dto.AssetInsert
	if !h.decode(w, r, &in) {
		return
	}
	out, err := h.assets.Insert(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if !h.decode(w, r, &in) {
		return
	}
	deleted, err := h.assets.Delete(r.Context(), in.IDs)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"deleted": deleted})
}
