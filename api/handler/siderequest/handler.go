// Package siderequest implements the side-question HTTP protocol.
package siderequest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/api/httpbase"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/chatmentions"
	siderequestcomponent "github.com/Autumn-27/artex/component/siderequest"
	"github.com/Autumn-27/artex/config"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
)

type Handler struct {
	mentions       component.ChatMentions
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
	applicationCtx, err := sideruntime.Context(cfg)
	if err != nil {
		return nil, fmt.Errorf("create side request handler: %w", err)
	}
	mentions, err := chatmentions.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{mentions: mentions, requests: requests, applicationCtx: applicationCtx}, nil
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
		// Resolve references only after the submission passes the locked reuse check.
		ctx := r.Context()
		input := dto.SideRequestInput{Question: in.Question, ClientID: in.ClientID}
		out, err := h.requests.Submit(ctx, prepared, input, func(question string) (string, error) {
			return h.mentions.Compose(ctx, question)
		})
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
	httpbase.WriteJSON(w, status, value)
}

func writeError(w http.ResponseWriter, err error) {
	httpbase.WriteError(w, err, apperrors.Invalid, apperrors.NotFound, apperrors.Conflict, apperrors.Unavailable, apperrors.RateLimited)
}
