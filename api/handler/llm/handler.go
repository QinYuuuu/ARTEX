// Package llm implements the model-management HTTP protocol.
package llm

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	llmcomponent "github.com/Autumn-27/artex/component/llm"
	"github.com/Autumn-27/artex/config"
)

type Handler struct{ llm component.LLM }

func New(cfg *config.Config) (*Handler, error) {
	service, err := llmcomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{llm: service}, nil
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

func decode(w http.ResponseWriter, r *http.Request, value any) bool {
	if err := json.NewDecoder(r.Body).Decode(value); err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, err.Error()))
		return false
	}
	return true
}

func (h *Handler) ready(w http.ResponseWriter, r *http.Request) bool {
	if err := h.llm.Ready(r.Context()); err != nil {
		writeError(w, err)
		return false
	}
	return true
}

func (h *Handler) Status(w http.ResponseWriter, r *http.Request) {
	out, err := h.llm.Status(r.Context())
	respond(w, 200, out, err)
}

func (h *Handler) Configure(w http.ResponseWriter, r *http.Request) {
	var in dto.LLMConfigInput
	if !decode(w, r, &in) {
		return
	}
	out, err := h.llm.Configure(r.Context(), in)
	respond(w, 200, out, err)
}

func (h *Handler) Test(w http.ResponseWriter, r *http.Request) {
	var in dto.LLMTestInput
	if !decode(w, r, &in) {
		return
	}
	out, err := h.llm.Test(r.Context(), in)
	respond(w, 200, out, err)
}

func (h *Handler) Models(w http.ResponseWriter, r *http.Request) {
	var in dto.LLMModelsInput
	if !decode(w, r, &in) {
		return
	}
	out, err := h.llm.Models(r.Context(), in)
	respond(w, 200, out, err)
}

func (h *Handler) Profiles(w http.ResponseWriter, r *http.Request) {
	out, err := h.llm.Profiles(r.Context())
	respond(w, 200, map[string]any{"profiles": out}, err)
}

func (h *Handler) SaveProfile(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	var in dto.LLMProfileInput
	if !decode(w, r, &in) {
		return
	}
	out, err := h.llm.SaveProfile(r.Context(), in)
	respond(w, 200, map[string]any{"id": out}, err)
}

func (h *Handler) DeleteProfile(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	// Preserve lenient path parsing: invalid ids were passed to the store as zero.
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	err := h.llm.DeleteProfile(r.Context(), id)
	respond(w, 200, map[string]any{"deleted": id}, err)
}

func (h *Handler) ActivateProfile(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	var in struct {
		ID int64 `json:"id"`
	}
	if !decode(w, r, &in) {
		return
	}
	err := h.llm.ActivateProfile(r.Context(), in.ID)
	respond(w, 200, map[string]bool{"ok": true}, err)
}

func (h *Handler) RetryPolicy(w http.ResponseWriter, r *http.Request) {
	out, err := h.llm.RetryPolicy(r.Context())
	respond(w, 200, out, err)
}

func (h *Handler) SaveRetryPolicy(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	var in dto.LLMRetryPolicy
	if !decode(w, r, &in) {
		return
	}
	out, err := h.llm.SaveRetryPolicy(r.Context(), in)
	respond(w, 200, out, err)
}

func (h *Handler) Pool(w http.ResponseWriter, r *http.Request) {
	out, err := h.llm.Pool(r.Context())
	respond(w, 200, out, err)
}

func (h *Handler) ResetPool(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	var in struct {
		ID int64 `json:"id"`
	}
	if !decode(w, r, &in) {
		return
	}
	out, err := h.llm.ResetPool(r.Context(), in.ID)
	respond(w, 200, out, err)
}

func (h *Handler) Records(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	out, err := h.llm.Records(r.Context(), dto.LLMRecordFilter{Model: q.Get("model"), Session: q.Get("session"), Task: q.Get("task"), Page: atoiDefault(q.Get("page"), 0), Size: atoiDefault(q.Get("size"), 50)})
	respond(w, 200, out, err)
}

func (h *Handler) Record(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, "invalid id"))
		return
	}
	out, err := h.llm.Record(r.Context(), id)
	respond(w, 200, out, err)
}

func (h *Handler) RecordTasks(w http.ResponseWriter, r *http.Request) {
	out, err := h.llm.RecordTasks(r.Context())
	respond(w, 200, map[string]any{"tasks": out}, err)
}

func (h *Handler) DeleteRecords(w http.ResponseWriter, r *http.Request) {
	out, err := h.llm.DeleteRecords(r.Context(), r.URL.Query().Get("task"))
	respond(w, 200, map[string]any{"deleted": out}, err)
}

func (h *Handler) TokenByModel(w http.ResponseWriter, r *http.Request) {
	out, err := h.llm.TokenByModel(r.Context(), r.URL.Query().Get("task"))
	respond(w, 200, map[string]any{"models": out}, err)
}

func atoiDefault(s string, fallback int) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return fallback
	}
	return n
}
