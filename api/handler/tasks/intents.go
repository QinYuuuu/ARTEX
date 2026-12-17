package tasks

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
)

const maxWorkerMessageRequestSize = 64 << 10

func (h *Handler) ControlIntent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	iid, err := strconv.ParseInt(r.PathValue("iid"), 10, 64)
	if err != nil || iid <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad intent id"})
		return
	}
	var request dto.IntentControlInput
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json: " + err.Error()})
		return
	}
	out, err := h.tasks.ControlIntent(r.Context(), id, iid, request)
	respond(w, out, err)
}

func (h *Handler) RerunIntent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := h.tasks.CheckExists(r.Context(), id); err != nil {
		respond(w, nil, err)
		return
	}
	out, err := h.tasks.RerunIntent(r.Context(), id, r.PathValue("iid"))
	respond(w, out, err)
}

func (h *Handler) RerunBlocked(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := h.tasks.CheckExists(r.Context(), id); err != nil {
		respond(w, nil, err)
		return
	}
	out, err := h.tasks.RerunBlocked(r.Context(), id)
	respond(w, out, err)
}

func (h *Handler) SendWorkerMessage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := h.tasks.CheckExists(r.Context(), id); err != nil {
		respond(w, nil, err)
		return
	}
	iid, err := strconv.ParseInt(r.PathValue("iid"), 10, 64)
	if err != nil || iid <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad intent id"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxWorkerMessageRequestSize)
	var request dto.WorkerMessageInput
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "请求体过大"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json: " + err.Error()})
		return
	}
	prepared, err := h.tasks.PrepareWorkerMessage(r.Context(), id, iid, request)
	if err != nil {
		respond(w, nil, err)
		return
	}
	agentMessage, err := h.mentions.Compose(r.Context(), prepared.Message)
	if err != nil {
		respond(w, nil, err)
		return
	}
	out, err := h.tasks.SendWorkerMessage(r.Context(), id, iid, prepared, agentMessage)
	respond(w, out, err)
}
