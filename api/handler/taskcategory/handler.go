// Package taskcategory implements the task category HTTP protocol.
package taskcategory

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/api/httpbase"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	categorycomponent "github.com/Autumn-27/artex/component/taskcategory"
	"github.com/Autumn-27/artex/config"
)

const maxRequestBytes = 16 << 10

type Handler struct{ categories component.TaskCategories }

func New(cfg *config.Config) (*Handler, error) {
	categories, err := categorycomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{categories: categories}, nil
}

func writeJSON(w http.ResponseWriter, status int, out any) {
	httpbase.WriteJSON(w, status, out)
}

func writeErr(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func respond(w http.ResponseWriter, status int, out any, err error) {
	if err == nil {
		writeJSON(w, status, out)
		return
	}
	httpbase.WriteError(w, err, apperrors.Invalid, apperrors.NotFound, apperrors.Conflict)
}

func decodeName(w http.ResponseWriter, r *http.Request) (string, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
	var request struct {
		Name *string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "请求正文过大")
		} else {
			writeErr(w, http.StatusBadRequest, err.Error())
		}
		return "", false
	}
	if request.Name == nil {
		return "", true
	}
	return *request.Name, true
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad task category id")
		return 0, false
	}
	return id, true
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	categories, err := h.categories.List(r.Context())
	// List failures have always been HTTP 500.
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"categories": categories})
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	name, ok := decodeName(w, r)
	if !ok {
		return
	}
	category, err := h.categories.Create(r.Context(), name)
	respond(w, http.StatusCreated, category, err)
}

func (h *Handler) Rename(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	name, ok := decodeName(w, r)
	if !ok {
		return
	}
	category, err := h.categories.Rename(r.Context(), id, name)
	respond(w, http.StatusOK, category, err)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	err := h.categories.Delete(r.Context(), id)
	respond(w, http.StatusOK, map[string]int64{"deleted": id}, err)
}
