// Package taskarchive implements the task archive HTTP protocol.
package taskarchive

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	archivecomponent "github.com/Autumn-27/artex/component/taskarchive"
	"github.com/Autumn-27/artex/config"
)

type Handler struct{ archives component.TaskArchives }

func New(cfg *config.Config) (*Handler, error) {
	archives, err := archivecomponent.NewManagement(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{archives: archives}, nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func respond(w http.ResponseWriter, status int, value any, err error) {
	if err == nil {
		writeJSON(w, status, value)
		return
	}
	status = http.StatusInternalServerError
	var app *apperrors.Error
	if errors.As(err, &app) {
		switch app.Kind {
		case apperrors.Invalid:
			status = http.StatusBadRequest
		case apperrors.NotFound:
			status = http.StatusNotFound
		case apperrors.Conflict:
			status = http.StatusConflict
		}
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func archiveID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "归档 id 无效"})
		return 0, false
	}
	return id, true
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	size, _ := strconv.Atoi(q.Get("size"))
	out, err := h.archives.List(r.Context(), dto.TaskArchiveQuery{Search: q.Get("q"), State: q.Get("state"), Page: page, Size: size})
	respond(w, http.StatusOK, out, err)
}

func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	id, ok := archiveID(w, r)
	if !ok {
		return
	}
	out, err := h.archives.Get(r.Context(), id)
	respond(w, http.StatusOK, out, err)
}

func (h *Handler) Queue(w http.ResponseWriter, r *http.Request) {
	out, err := h.archives.Queue(r.Context(), r.PathValue("id"))
	respond(w, http.StatusAccepted, out, err)
}

func (h *Handler) Restore(w http.ResponseWriter, r *http.Request) {
	id, ok := archiveID(w, r)
	if !ok {
		return
	}
	out, err := h.archives.Restore(r.Context(), id)
	respond(w, http.StatusAccepted, out, err)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	id, ok := archiveID(w, r)
	if !ok {
		return
	}
	out, err := h.archives.Delete(r.Context(), id)
	respond(w, http.StatusAccepted, out, err)
}

type batchRequest struct {
	TaskIDs    []string `json:"task_ids"`
	ArchiveIDs []int64  `json:"archive_ids"`
}

func decodeBatch(w http.ResponseWriter, r *http.Request) (batchRequest, bool) {
	var in batchRequest
	// Preserve the single JSON value decoder and existing body-size behavior.
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return in, false
	}
	return in, true
}

func (h *Handler) QueueBatch(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeBatch(w, r)
	if !ok {
		return
	}
	out, err := h.archives.QueueBatch(r.Context(), in.TaskIDs)
	respond(w, http.StatusAccepted, out, err)
}

func (h *Handler) RestoreBatch(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeBatch(w, r)
	if !ok {
		return
	}
	out, err := h.archives.RestoreBatch(r.Context(), in.ArchiveIDs)
	respond(w, http.StatusAccepted, out, err)
}

func (h *Handler) DeleteBatch(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeBatch(w, r)
	if !ok {
		return
	}
	out, err := h.archives.DeleteBatch(r.Context(), in.ArchiveIDs)
	respond(w, http.StatusAccepted, out, err)
}
