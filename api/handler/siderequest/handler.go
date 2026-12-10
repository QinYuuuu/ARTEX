// Package siderequest implements the side-question HTTP protocol.
package siderequest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	siderequestcomponent "github.com/Autumn-27/artex/component/siderequest"
	"github.com/Autumn-27/artex/config"
	sidecompat "github.com/Autumn-27/artex/internal/compat/siderequest"
)

type Handler struct {
	requests       component.SideRequest
	applicationCtx context.Context
}

// New constructs its component internally and borrows the application's stream
// lifetime. It starts no workers and never replaces shared state.
func New(cfg *config.Config) (*Handler, error) {
	requests, err := siderequestcomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	applicationCtx, err := sidecompat.Context(cfg)
	if err != nil {
		return nil, fmt.Errorf("create side request handler: %w", err)
	}
	return &Handler{requests: requests, applicationCtx: applicationCtx}, nil
}

func (h *Handler) Conversation(w http.ResponseWriter, r *http.Request) {
	h.questions(w, r, "conversation")
}

func (h *Handler) Main(w http.ResponseWriter, r *http.Request) {
	h.questions(w, r, "main")
}
func (h *Handler) Worker(w http.ResponseWriter, r *http.Request) {
	h.questions(w, r, "worker")
}

func parseID(value string) int64 {
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0
	}
	return id
}

func (h *Handler) questions(w http.ResponseWriter, r *http.Request, kind string) {
	prepared, err := h.requests.Prepare(r.Context(), dto.SideRequestParentRef{
		Kind: kind, ID: parseID(r.PathValue("id")), TaskKey: r.PathValue("id"), IntentID: parseID(r.PathValue("iid")),
	}, r.Method != http.MethodDelete)
	if err != nil {
		writeError(w, err)
		return
	}
	switch r.Method {
	case http.MethodDelete:
		if err := h.requests.Clear(r.Context(), prepared.Parent); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"cleared": true})
	case http.MethodGet:
		before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
		out, err := h.requests.History(r.Context(), prepared, before)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	default:
		r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
		var in struct {
			Question string `json:"question"`
			ClientID string `json:"client_request_id"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			writeError(w, apperrors.New(apperrors.Invalid, "bad json"))
			return
		}
		out, err := h.requests.Submit(r.Context(), prepared, dto.SideRequestInput{Question: in.Question, ClientID: in.ClientID})
		if err != nil {
			writeError(w, err)
			return
		}
		status := http.StatusAccepted
		if out.Reused {
			status = http.StatusOK
		}
		writeJSON(w, status, out.Request)
	}
}

func (h *Handler) Cancel(w http.ResponseWriter, r *http.Request) {
	if err := h.requests.Cancel(r.Context(), r.PathValue("requestID")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"cancelled": true})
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
		case apperrors.RateLimited:
			status = http.StatusTooManyRequests
		}
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
