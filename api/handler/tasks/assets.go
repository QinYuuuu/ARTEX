package tasks

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
)

const maxTaskAssetRequestBytes = 512 << 10

func (h *Handler) AttachAssets(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := h.tasks.CheckExists(r.Context(), id); err != nil {
		respond(w, nil, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxTaskAssetRequestBytes)
	var request dto.TaskAssetAttachInput
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "请求正文过大"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	out, err := h.tasks.AttachAssets(r.Context(), id, request)
	if err != nil {
		respond(w, nil, err)
		return
	}
	if out.Scope != nil {
		writeJSON(w, http.StatusOK, out.Scope)
		return
	}
	writeJSON(w, http.StatusOK, out.Mutation)
}

func (h *Handler) DetachAsset(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := h.tasks.CheckExists(r.Context(), id); err != nil {
		respond(w, nil, err)
		return
	}
	assetID, err := strconv.ParseInt(r.PathValue("assetID"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad asset id"})
		return
	}
	detached, err := h.tasks.DetachAsset(r.Context(), id, assetID)
	if err != nil {
		respond(w, nil, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"detached": detached})
}
