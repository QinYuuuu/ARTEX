// Package tasks implements task query and display metadata HTTP endpoints.
package tasks

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Autumn-27/artex/api/httpbase"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/chatmentions"
	taskcomponent "github.com/Autumn-27/artex/component/tasks"
	"github.com/Autumn-27/artex/config"
)

const maxMetadataRequestSize = 16 << 10

type Handler struct {
	mentions component.ChatMentions
	tasks    component.Tasks
}

func New(cfg *config.Config) (*Handler, error) {
	tasks, err := taskcomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	mentions, err := chatmentions.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{mentions: mentions, tasks: tasks}, nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	httpbase.WriteJSON(w, status, value)
}

func respond(w http.ResponseWriter, value any, err error) {
	if err == nil {
		writeJSON(w, http.StatusOK, value)
		return
	}
	httpbase.WriteError(w, err, apperrors.Invalid, apperrors.NotFound, apperrors.Conflict, apperrors.Unavailable)
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	out, err := h.tasks.List(r.Context())
	respond(w, out, err)
}

func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	out, err := h.tasks.Get(r.Context(), r.PathValue("id"))
	respond(w, out, err)
}

func (h *Handler) UpdateMetadata(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	// Preserve missing-task precedence over malformed or oversized request bodies.
	if err := h.tasks.CheckExists(r.Context(), id); err != nil {
		respond(w, nil, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxMetadataRequestSize)
	var request dto.TaskMetadataPatch
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		status, message := http.StatusBadRequest, err.Error()
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			status, message = http.StatusRequestEntityTooLarge, "请求正文过大"
		}
		writeJSON(w, status, map[string]string{"error": message})
		return
	}
	out, err := h.tasks.UpdateMetadata(r.Context(), id, request)
	respond(w, out, err)
}
