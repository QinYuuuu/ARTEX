// Package company implements the company HTTP protocol.
package company

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	companycomponent "github.com/Autumn-27/artex/component/company"
	"github.com/Autumn-27/artex/config"
)

type Handler struct{ companies component.Company }

func New(cfg *config.Config) (*Handler, error) {
	s, err := companycomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{companies: s}, nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeErr(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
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
	writeErr(w, status, err.Error())
}

func respond(w http.ResponseWriter, status int, out any, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, status, out)
}

func (h *Handler) ready(w http.ResponseWriter, r *http.Request) bool {
	if err := h.companies.Ready(r.Context()); err != nil {
		writeError(w, err)
		return false
	}
	return true
}

func (h *Handler) id(w http.ResponseWriter, r *http.Request, message string) (int64, bool) {
	if !h.ready(w, r) {
		return 0, false
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, message)
		return 0, false
	}
	return id, true
}

const maxCompanyMutationBodyBytes = 2 << 20

func decodeCompanyMutationRequest(w http.ResponseWriter, r *http.Request, value any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxCompanyMutationBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(value); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "请求正文过大")
		} else {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		}
		return false
	}
	return true
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	out, err := h.companies.List(r.Context())
	respond(w, http.StatusOK, out, err)
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	var in struct {
		Name  string                 `json:"name"`
		Logo  string                 `json:"logo"`
		Scope dto.CompanyScopeInputs `json:"scope"`
	}
	if !decodeCompanyMutationRequest(w, r, &in) {
		return
	}
	out, err := h.companies.Create(r.Context(), dto.CompanyCreate{Name: in.Name, Logo: in.Logo, Scope: in.Scope})
	respond(w, http.StatusCreated, out, err)
}

func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r, "invalid id")
	if !ok {
		return
	}
	out, err := h.companies.Get(r.Context(), id)
	respond(w, http.StatusOK, out, err)
}

func (h *Handler) UpdateScope(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r, "invalid company id")
	if !ok {
		return
	}
	var in struct {
		Scope  dto.CompanyScopeInputs `json:"scope"`
		Reason string                 `json:"reason"`
		Reset  bool                   `json:"reset"`
	}
	if !decodeCompanyMutationRequest(w, r, &in) {
		return
	}
	out, err := h.companies.UpdateScope(r.Context(), id, dto.CompanyScopeUpdate{Scope: in.Scope, Reason: in.Reason, Reset: in.Reset})
	respond(w, http.StatusOK, out, err)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r, "invalid id")
	if !ok {
		return
	}
	var req struct {
		DeleteAssets bool `json:"delete_assets"`
	}
	// The body is optional. Only an actual empty body is ignored; malformed or
	// trailing JSON is a client error.
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(&req); err != nil {
		if !errors.Is(err, io.EOF) {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
	} else {
		var trailing any
		if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
			if err == nil {
				writeErr(w, http.StatusBadRequest, "invalid JSON: multiple values")
			} else {
				writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			}
			return
		}
	}

	n, err := h.companies.Delete(r.Context(), id, req.DeleteAssets)
	respond(w, http.StatusOK, map[string]any{"deleted": 1, "assets_deleted": n}, err)
}

func (h *Handler) Reattribute(w http.ResponseWriter, r *http.Request) {
	err := h.companies.Reattribute(r.Context())
	respond(w, http.StatusOK, map[string]bool{"ok": true}, err)
}
