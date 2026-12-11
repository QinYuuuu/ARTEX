package tasks

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Autumn-27/artex/common/dto"
)

const maxCategoryRequestSize = 16 << 10

func (h *Handler) UpdateCategory(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	// Preserve the missing-task precedence over body decoding.
	if err := h.tasks.CheckExists(r.Context(), id); err != nil {
		respond(w, nil, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxCategoryRequestSize)
	var request struct {
		CategoryID json.RawMessage `json:"category_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	patch, ok := decodeCategoryPatch(w, request.CategoryID)
	if !ok {
		return
	}
	out, err := h.tasks.UpdateCategory(r.Context(), id, patch)
	respond(w, out, err)
}

func (h *Handler) UpdateCategoryBatch(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxCategoryRequestSize)
	var request struct {
		TaskIDs    []string        `json:"task_ids"`
		CategoryID json.RawMessage `json:"category_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "请求正文过大"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	patch, ok := decodeCategoryPatch(w, request.CategoryID)
	if !ok {
		return
	}
	out, err := h.tasks.UpdateCategoryBatch(r.Context(), dto.TaskCategoryBatchInput{
		TaskIDs: request.TaskIDs, CategoryID: patch.CategoryID, Present: patch.Present,
	})
	respond(w, out, err)
}

// decodeCategoryPatch preserves the existing distinction between an omitted
// key (invalid) and an explicit null (clear the category).
func decodeCategoryPatch(w http.ResponseWriter, raw json.RawMessage) (dto.TaskCategoryPatch, bool) {
	if len(raw) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "category_id is required"})
		return dto.TaskCategoryPatch{}, false
	}
	patch := dto.TaskCategoryPatch{Present: true}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return patch, true
	}
	var id int64
	if err := json.Unmarshal(raw, &id); err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "任务分类 id 无效"})
		return dto.TaskCategoryPatch{}, false
	}
	patch.CategoryID = &id
	return patch, true
}
