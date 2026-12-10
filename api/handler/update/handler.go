// Package update implements the update JSON and SSE protocols.
package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	updatecomponent "github.com/Autumn-27/artex/component/update"
	"github.com/Autumn-27/artex/config"
)

type Handler struct{ updates component.Update }

func New(cfg *config.Config, version string) (*Handler, error) {
	service, err := updatecomponent.New(cfg, version)
	if err != nil {
		return nil, err
	}
	return &Handler{updates: service}, nil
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
		case apperrors.Conflict:
			status = http.StatusConflict
		case apperrors.Upstream:
			status = http.StatusBadGateway
		case apperrors.Unavailable:
			status = http.StatusServiceUnavailable
		}
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

// Check reports upstream errors in the JSON body with HTTP 200.
func (h *Handler) Check(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.updates.Check(r.Context(), r.URL.Query().Get("force") != ""))
}

func (h *Handler) Apply(w http.ResponseWriter, r *http.Request) {
	out, err := h.updates.Apply(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, out)
}

func (h *Handler) Rollback(w http.ResponseWriter, r *http.Request) {
	if err := h.updates.Rollback(r.Context()); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"ok": true})
}

func (h *Handler) Stream(w http.ResponseWriter, r *http.Request) { h.stream(w, r, 20*time.Second) }

func (h *Handler) stream(w http.ResponseWriter, r *http.Request, heartbeat time.Duration) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, 500, map[string]string{"error": "streaming unsupported"})
		return
	}
	stream := h.updates.OpenStream()
	defer h.updates.CloseStream(stream.ID)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	send := func(line dto.UpdateProgress) error {
		raw, _ := json.Marshal(line)
		if _, err := fmt.Fprintf(w, "data: %s\n\n", raw); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}
	if send(stream.Current) != nil {
		return
	}
	nextPing := time.Now().Add(heartbeat)
	for {
		if r.Context().Err() != nil {
			return
		}
		if !time.Now().Before(nextPing) {
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
			nextPing = time.Now().Add(heartbeat)
		}
		if r.Context().Err() != nil {
			return
		}
		// A deadline permits heartbeats without exposing a channel or launching a
		// second reader goroutine. Incoming progress does not postpone the heartbeat.
		ctx, cancel := context.WithDeadline(r.Context(), nextPing)
		line, err := h.updates.Next(ctx, stream.ID)
		cancel()
		if errors.Is(err, context.DeadlineExceeded) && r.Context().Err() == nil {
			continue
		}
		if err != nil {
			return
		}
		if send(line) != nil {
			return
		}
	}
}
