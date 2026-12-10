// Package traffic implements captured-traffic JSON and download protocols.
package traffic

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	trafficcomponent "github.com/Autumn-27/artex/component/traffic"
	"github.com/Autumn-27/artex/config"
)

type Handler struct{ traffic component.Traffic }

func New(cfg *config.Config) (*Handler, error) {
	service, err := trafficcomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{traffic: service}, nil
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

func queryInt(r *http.Request, key string, fallback int) int {
	if n, err := strconv.Atoi(r.URL.Query().Get(key)); err == nil {
		return n
	}
	return fallback
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	out := h.traffic.List(r.Context(), dto.TrafficQuery{Host: q.Get("host"), Method: q.Get("method"), Query: q.Get("q"), Body: q.Get("body"), Path: q.Get("path"), Status: q.Get("status"), RespMin: int64(queryInt(r, "resp_min", -1)), RespMax: int64(queryInt(r, "resp_max", -1)), Sort: q.Get("sort"), Order: q.Get("order"), Page: queryInt(r, "page", 0), Size: queryInt(r, "size", 100)})
	if !out.Available {
		writeJSON(w, 200, map[string]any{"enabled": false, "exchanges": []dto.TrafficExchange{}})
		return
	}
	writeJSON(w, 200, out)
}

func (h *Handler) Hosts(w http.ResponseWriter, r *http.Request) {
	out, err := h.traffic.Hosts(r.Context())
	respond(w, map[string]any{"hosts": out}, err)
}

func (h *Handler) DeleteHost(w http.ResponseWriter, r *http.Request) {
	n, err := h.traffic.DeleteHost(r.Context(), r.URL.Query().Get("host"))
	respond(w, map[string]int64{"deleted": n}, err)
}

func (h *Handler) DeleteHosts(w http.ResponseWriter, r *http.Request) {
	if err := h.traffic.Ready(r.Context()); err != nil {
		writeError(w, err)
		return
	}
	var in struct {
		Hosts []string `json:"hosts"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, "invalid body"))
		return
	}
	n, err := h.traffic.DeleteHosts(r.Context(), in.Hosts)
	respond(w, map[string]int64{"deleted": n}, err)
}

func (h *Handler) DeleteAll(w http.ResponseWriter, r *http.Request) {
	out, err := h.traffic.DeleteAll(r.Context())
	respond(w, out, err)
}

func (h *Handler) Exchange(w http.ResponseWriter, r *http.Request) {
	out, err := h.traffic.Exchange(r.Context(), r.URL.Query().Get("id"))
	respond(w, out, err)
}

func (h *Handler) Blob(w http.ResponseWriter, r *http.Request) {
	blob, err := h.traffic.OpenBlob(r.Context(), r.URL.Query().Get("hash"))
	if err != nil {
		writeError(w, err)
		return
	}
	defer h.traffic.CloseBlob(blob.ID)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(blob.Size, 10))
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", blob.Hash+".bin"))
	for {
		data, readErr := h.traffic.ReadBlob(r.Context(), blob.ID)
		if len(data) > 0 {
			n, writeErr := w.Write(data)
			if writeErr == nil && n != len(data) {
				writeErr = io.ErrShortWrite
			}
			if writeErr != nil {
				log.Printf("[traffic] 下载 blob %s 中断：%v", blob.Hash, writeErr)
				return
			}
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				log.Printf("[traffic] 下载 blob %s 中断：%v", blob.Hash, readErr)
			}
			return
		}
	}
}
