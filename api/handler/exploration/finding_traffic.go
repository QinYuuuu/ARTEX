package exploration

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
)

func (h *Handler) findingTrafficAccess(w http.ResponseWriter, r *http.Request, write bool) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, 400, map[string]string{"error": "invalid finding id"})
		return 0, false
	}
	if err = h.queries.FindingTrafficAccess(r.Context(), id, r.URL.Query().Get("context_task"), write); err != nil {
		writeError(w, err)
		return 0, false
	}
	return id, true
}

func bindingID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("binding_id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, 400, map[string]string{"error": "invalid binding id"})
		return 0, false
	}
	return id, true
}

func (h *Handler) FindingTraffic(w http.ResponseWriter, r *http.Request) {
	id, ok := h.findingTrafficAccess(w, r, false)
	if !ok {
		return
	}
	out, err := h.queries.FindingTraffic(r.Context(), id)
	respond(w, 200, out, err)
}

func (h *Handler) BindFindingTraffic(w http.ResponseWriter, r *http.Request) {
	id, ok := h.findingTrafficAccess(w, r, true)
	if !ok {
		return
	}
	var body struct {
		Refs []dto.TrafficRef `json:"traffic_refs"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid body"})
		return
	}
	out, err := h.queries.BindFindingTraffic(r.Context(), id, body.Refs)
	respond(w, 200, out, err)
}

func (h *Handler) EditFindingTraffic(w http.ResponseWriter, r *http.Request) {
	id, ok := h.findingTrafficAccess(w, r, true)
	if !ok {
		return
	}
	var body struct {
		Version *int64   `json:"version"`
		Role    *string  `json:"role"`
		Note    *string  `json:"note"`
		Order   []string `json:"binding_ids"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil || body.Version == nil {
		writeJSON(w, 400, map[string]string{"error": "version 和有效请求体必填"})
		return
	}
	in := dto.FindingTrafficEdit{FindingID: id, Version: *body.Version, Role: body.Role, Note: body.Note, Delete: r.Method == http.MethodDelete}
	if r.Method == http.MethodPut {
		if body.Order == nil {
			writeJSON(w, 400, map[string]string{"error": "binding_ids 必填"})
			return
		}
		in.Order = []int64{}
		for _, raw := range body.Order {
			bid, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || bid <= 0 {
				writeJSON(w, 400, map[string]string{"error": "invalid binding id"})
				return
			}
			in.Order = append(in.Order, bid)
		}
	} else {
		bid, ok := bindingID(w, r)
		if !ok {
			return
		}
		in.BindingID = bid
	}
	if err := h.queries.EditFindingTraffic(r.Context(), in); err != nil {
		writeError(w, err)
		return
	}
	h.FindingTraffic(w, r)
}

func (h *Handler) FindingTrafficDetail(w http.ResponseWriter, r *http.Request) {
	id, ok := h.findingTrafficAccess(w, r, false)
	if !ok {
		return
	}
	bid, ok := bindingID(w, r)
	if !ok {
		return
	}
	out, err := h.queries.FindingTrafficDetail(r.Context(), id, bid)
	respond(w, 200, out, err)
}

func (h *Handler) FindingTrafficBody(w http.ResponseWriter, r *http.Request) {
	id, ok := h.findingTrafficAccess(w, r, false)
	if !ok {
		return
	}
	bid, ok := bindingID(w, r)
	if !ok {
		return
	}
	binding, err := h.queries.FindingTrafficBinding(r.Context(), id, bid)
	if err != nil {
		writeError(w, err)
		return
	}
	side := r.URL.Query().Get("side")
	if r.URL.Query().Get("download") == "1" {
		out, err := h.queries.FindingTrafficDownload(r.Context(), binding, side)
		if err != nil {
			writeError(w, err)
			return
		}
		defer h.queries.CloseFindingDownload(out.ID)
		w.Header().Set("Content-Type", out.ContentType)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, out.Filename))
		w.Header().Set("Content-Length", strconv.FormatInt(out.Size, 10))
		_, _ = io.Copy(w, findingDownloadReader{ctx: r.Context(), queries: h.queries, id: out.ID})
		return
	}
	offset, length := int64(0), int64(8192)
	for name, dst := range map[string]*int64{"offset": &offset, "length": &length} {
		if raw := r.URL.Query().Get(name); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				writeJSON(w, 422, map[string]string{"error": err.Error()})
				return
			}
			*dst = n
		}
	}
	out, err := h.queries.FindingTrafficPreview(r.Context(), binding.Snapshot, side, offset, length)
	respond(w, 200, out, err)
}
