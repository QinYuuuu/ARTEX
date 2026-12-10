// Package notify implements the notification management HTTP protocol.
package notify

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	notifycomponent "github.com/Autumn-27/artex/component/notify"
	"github.com/Autumn-27/artex/config"
)

type Handler struct{ notify component.Notify }

func New(cfg *config.Config) (*Handler, error) {
	service, err := notifycomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{notify: service}, nil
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
		case apperrors.Unavailable:
			status = http.StatusServiceUnavailable
		case apperrors.Upstream:
			status = http.StatusBadGateway
		}
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func respond(w http.ResponseWriter, out any, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) ready(w http.ResponseWriter, r *http.Request) bool {
	if err := h.notify.Ready(r.Context()); err != nil {
		writeError(w, err)
		return false
	}
	return true
}

func pathID(w http.ResponseWriter, r *http.Request, label string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, label+" id 无效"))
		return 0, false
	}
	return id, true
}

func decode(w http.ResponseWriter, r *http.Request, in *dto.NotifyChannelInput) bool {
	if err := json.NewDecoder(r.Body).Decode(in); err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, "请求体不是合法 JSON: "+err.Error()))
		return false
	}
	return true
}

func (h *Handler) Meta(w http.ResponseWriter, r *http.Request) {
	out, err := h.notify.Meta(r.Context())
	respond(w, out, err)
}

func (h *Handler) ListChannels(w http.ResponseWriter, r *http.Request) {
	out, err := h.notify.ListChannels(r.Context())
	respond(w, map[string]any{"channels": out}, err)
}

func (h *Handler) CreateChannel(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	var in dto.NotifyChannelInput
	if !decode(w, r, &in) {
		return
	}
	id, err := h.notify.CreateChannel(r.Context(), in)
	respond(w, map[string]int64{"id": id}, err)
}

func (h *Handler) UpdateChannel(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	id, ok := pathID(w, r, "渠道")
	if !ok {
		return
	}
	if err := h.notify.CheckChannel(r.Context(), id); err != nil {
		writeError(w, err)
		return
	}
	var in dto.NotifyChannelInput
	if !decode(w, r, &in) {
		return
	}
	id, err := h.notify.UpdateChannel(r.Context(), id, in)
	respond(w, map[string]int64{"id": id}, err)
}

func (h *Handler) DeleteChannel(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	id, ok := pathID(w, r, "渠道")
	if !ok {
		return
	}
	err := h.notify.DeleteChannel(r.Context(), id)
	respond(w, map[string]bool{"ok": true}, err)
}

func (h *Handler) TestChannel(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	id, ok := pathID(w, r, "渠道")
	if !ok {
		return
	}
	out, err := h.notify.TestChannel(r.Context(), id)
	respond(w, out, err)
}

func (h *Handler) ListDeliveries(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	q := dto.NotifyDeliveryQuery{State: r.URL.Query().Get("state"), EventKind: r.URL.Query().Get("event_kind"), Page: queryInt(r, "page", 1), PageSize: queryInt(r, "page_size", 50)}
	if id, err := strconv.Atoi(r.URL.Query().Get("channel_id")); err == nil {
		q.ChannelID = int64(id)
	}
	out, err := h.notify.ListDeliveries(r.Context(), q)
	respond(w, out, err)
}

func (h *Handler) RetryDelivery(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	id, ok := pathID(w, r, "投递")
	if !ok {
		return
	}
	err := h.notify.RetryDelivery(r.Context(), id)
	respond(w, map[string]bool{"ok": true}, err)
}

// queryInt reads an int query param with a default fallback.
func queryInt(r *http.Request, key string, def int) int {
	if v := r.URL.Query().Get(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return def
}
