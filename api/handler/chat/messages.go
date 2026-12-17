package chat

import (
	"encoding/json"
	"net/http"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

func (h *Handler) Send(w http.ResponseWriter, r *http.Request) {
	task, err := h.chat.Prepare(r.Context(), r.URL.Query().Get("task"))
	if err != nil {
		writeError(w, err)
		return
	}
	var in struct {
		Message     string               `json:"message"`
		Attachments []dto.ChatAttachment `json:"attachments,omitempty"`
		Seg         *int                 `json:"seg,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, err.Error()))
		return
	}
	agentMessage, err := h.mentions.Compose(r.Context(), in.Message)
	if err != nil {
		writeError(w, err)
		return
	}
	out, err := h.chat.Send(r.Context(), task, dto.ChatInput{Message: in.Message, Attachments: in.Attachments, Seg: in.Seg}, agentMessage)
	if err != nil {
		writeError(w, err)
		return
	}
	if out.Accepted {
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "accepted", "mode": out.Mode})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"reply": out.Reply, "mode": out.Mode})
}

func (h *Handler) Status(w http.ResponseWriter, r *http.Request) {
	running, err := h.chat.Status(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"running": running})
}

func (h *Handler) Stop(w http.ResponseWriter, r *http.Request) {
	status, err := h.chat.Stop(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": status})
}
