// Package logs implements the backend log JSON and SSE protocols.
package logs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	logscomponent "github.com/Autumn-27/artex/component/logs"
	"github.com/Autumn-27/artex/config"
)

type Handler struct{ logs component.Logs }

func New(cfg *config.Config) (*Handler, error) {
	service, err := logscomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{logs: service}, nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func queryInt(r *http.Request, key string, fallback int) int {
	if value, err := strconv.Atoi(r.URL.Query().Get(key)); err == nil {
		return value
	}
	return fallback
}

func (h *Handler) Recent(w http.ResponseWriter, r *http.Request) {
	out := h.logs.Recent(r.Context(), int64(queryInt(r, "since", 0)), queryInt(r, "limit", 500))
	writeJSON(w, 200, out)
}

func (h *Handler) History(w http.ResponseWriter, r *http.Request) {
	out, err := h.logs.History(r.Context(), int64(queryInt(r, "before", 0)), queryInt(r, "limit", 200))
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, out)
}

func (h *Handler) Stream(w http.ResponseWriter, r *http.Request) { h.stream(w, r, 20*time.Second) }

func (h *Handler) stream(w http.ResponseWriter, r *http.Request, heartbeat time.Duration) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, 500, map[string]string{"error": "streaming unsupported"})
		return
	}
	stream := h.logs.OpenStream(r.Context(), int64(queryInt(r, "since", 0)))
	defer h.logs.CloseStream(stream.ID)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	send := func(line dto.LogLine) error {
		raw, _ := json.Marshal(line)
		if _, err := fmt.Fprintf(w, "data: %s\n\n", raw); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}
	for _, line := range stream.Items {
		if send(line) != nil {
			return
		}
	}
	flusher.Flush()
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
		// second reader goroutine. Incoming logs do not postpone the heartbeat.
		ctx, cancel := context.WithDeadline(r.Context(), nextPing)
		line, err := h.logs.Next(ctx, stream.ID)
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
