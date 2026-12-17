// Package conversation implements the chat-thread HTTP protocol.
package conversation

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/api/httpbase"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/chatmentions"
	conversationcomponent "github.com/Autumn-27/artex/component/conversation"
	"github.com/Autumn-27/artex/config"
	convruntime "github.com/Autumn-27/artex/internal/runtime/conversation"
)

const maxRequestBytes = 64 << 10

type Handler struct {
	mentions       component.ChatMentions
	conversations  component.Conversation
	applicationCtx context.Context
}

func New(cfg *config.Config) (*Handler, error) {
	service, err := conversationcomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	mentions, err := chatmentions.New(cfg)
	if err != nil {
		return nil, err
	}
	applicationCtx, err := convruntime.LookupContext(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{mentions: mentions, conversations: service, applicationCtx: applicationCtx}, nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	httpbase.WriteJSON(w, status, value)
}

func writeError(w http.ResponseWriter, err error) {
	httpbase.WriteError(w, err, apperrors.Invalid, apperrors.NotFound, apperrors.Conflict, apperrors.Unavailable)
}

func decode(w http.ResponseWriter, r *http.Request, value any, limited bool) bool {
	if limited {
		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
	}
	if err := json.NewDecoder(r.Body).Decode(value); err != nil {
		var tooLarge *http.MaxBytesError
		if limited && errors.As(err, &tooLarge) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "请求正文过大"})
		} else {
			writeError(w, apperrors.New(apperrors.Invalid, err.Error()))
		}
		return false
	}
	return true
}

func (h *Handler) ready(w http.ResponseWriter, r *http.Request) bool {
	if err := h.conversations.Ready(r.Context()); err != nil {
		writeError(w, err)
		return false
	}
	return true
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) (dto.Conversation, bool) {
	if !h.ready(w, r) {
		return dto.Conversation{}, false
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, "bad conversation id"))
		return dto.Conversation{}, false
	}
	c, err := h.conversations.Get(r.Context(), id)
	if err != nil {
		writeError(w, err)
		return dto.Conversation{}, false
	}
	return c, true
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	items, err := h.conversations.List(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"conversations": items})
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	var in struct {
		AgentKey     string `json:"agent_key"`
		Title        string `json:"title"`
		LLMProfileID *int64 `json:"llm_profile_id"`
	}
	if !decode(w, r, &in, true) {
		return
	}
	c, err := h.conversations.Create(r.Context(), dto.ConversationCreate{AgentKey: in.AgentKey, Title: in.Title, LLMProfileID: in.LLMProfileID})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, c)
}

func (h *Handler) Rename(w http.ResponseWriter, r *http.Request) {
	c, ok := h.get(w, r)
	if !ok {
		return
	}
	var in struct {
		Title  *string `json:"title"`
		Pinned *bool   `json:"pinned"`
	}
	if !decode(w, r, &in, true) {
		return
	}
	updated, err := h.conversations.Rename(r.Context(), c, dto.ConversationPatch{Title: in.Title, Pinned: in.Pinned})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, updated)
}

func (h *Handler) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	c, ok := h.get(w, r)
	if !ok {
		return
	}
	var in struct {
		LLMProfileID *int64 `json:"llm_profile_id"`
	}
	if !decode(w, r, &in, true) {
		return
	}
	if err := h.conversations.UpdateProfile(r.Context(), c, in.LLMProfileID); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	c, ok := h.get(w, r)
	if !ok {
		return
	}
	if err := h.conversations.Delete(r.Context(), c); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]int64{"deleted": c.ID})
}

func (h *Handler) DeleteBatch(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if !decode(w, r, &in, true) {
		return
	}
	items, err := h.conversations.DeleteBatch(r.Context(), in.IDs)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (h *Handler) Messages(w http.ResponseWriter, r *http.Request) {
	c, ok := h.get(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	limit, err := strconv.Atoi(query.Get("limit"))
	if err != nil {
		limit = 200
	}
	before, _ := strconv.ParseInt(query.Get("before"), 10, 64)
	in := dto.ConversationMessageQuery{Limit: limit, Before: before}
	if value := query.Get("since"); value != "" {
		since, _ := strconv.ParseInt(value, 10, 64)
		in.Since = &since
	}
	out, err := h.conversations.Messages(r.Context(), c, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, out)
}

func (h *Handler) Detail(w http.ResponseWriter, r *http.Request) {
	c, ok := h.get(w, r)
	if !ok {
		return
	}
	seq, err := strconv.ParseInt(r.PathValue("seq"), 10, 64)
	if err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, "bad seq"))
		return
	}
	detail, err := h.conversations.Detail(r.Context(), c, seq)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"detail": detail})
}

func (h *Handler) Send(w http.ResponseWriter, r *http.Request) {
	c, ok := h.get(w, r)
	if !ok {
		return
	}
	var in struct {
		Message     string               `json:"message"`
		Attachments []dto.ChatAttachment `json:"attachments,omitempty"`
	}
	// Message sends retain their original decoder without the metadata body cap.
	if !decode(w, r, &in, false) {
		return
	}
	var agentMessage string
	if msg := strings.TrimSpace(in.Message); msg != "" {
		// Reference preparation uses the same application lifetime as the conversation turn.
		var err error
		agentMessage, err = h.mentions.Compose(h.applicationCtx, msg)
		if err != nil {
			writeError(w, err)
			return
		}
	}
	if err := h.conversations.Send(r.Context(), c, dto.ChatInput{Message: in.Message, Attachments: in.Attachments}, agentMessage); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 202, map[string]string{"status": "accepted"})
}

func (h *Handler) Stop(w http.ResponseWriter, r *http.Request) {
	c, ok := h.get(w, r)
	if !ok {
		return
	}
	status, err := h.conversations.Stop(r.Context(), c)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"status": status})
}
