package exploration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
)

func findingFilterFromQuery(q url.Values) dto.FindingFilter {
	return dto.FindingFilter{Severity: q.Get("severity"), Status: q.Get("status"), VulnClass: q.Get("vulnclass"), TaskID: q.Get("task_id"), Query: q.Get("q"), Sort: q.Get("sort"), AssetScope: q.Get("asset_scope")}
}

func findingQuery(r *http.Request, limit int) dto.FindingQuery {
	q := r.URL.Query()
	return dto.FindingQuery{Task: q.Get("task"), Page: atoiDefault(q.Get("page"), 1), Limit: atoiDefault(q.Get("limit"), limit), Paged: q.Get("page") != "" || q.Get("limit") != "", Filter: findingFilterFromQuery(q)}
}

func findingID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id := int64(atoiDefault(r.PathValue("id"), 0))
	if id <= 0 {
		writeJSON(w, 400, map[string]string{"error": "bad finding id"})
		return 0, false
	}
	return id, true
}

func (h *Handler) Findings(w http.ResponseWriter, r *http.Request) {
	out, err := h.queries.Findings(r.Context(), findingQuery(r, 20))
	if out.Paged {
		respond(w, 200, out, err)
	} else {
		respond(w, 200, out.Items, err)
	}
}

func (h *Handler) FindingGroups(w http.ResponseWriter, r *http.Request) {
	out, err := h.queries.FindingGroups(r.Context(), findingQuery(r, 10))
	respond(w, 200, out, err)
}

func (h *Handler) FindingAssetTree(w http.ResponseWriter, r *http.Request) {
	out, err := h.queries.FindingAssetTree(r.Context(), findingFilterFromQuery(r.URL.Query()))
	respond(w, 200, out, err)
}

func (h *Handler) FindingStats(w http.ResponseWriter, r *http.Request) {
	out, err := h.queries.FindingStats(r.Context())
	respond(w, 200, out, err)
}

func (h *Handler) GetFinding(w http.ResponseWriter, r *http.Request) {
	id, ok := findingID(w, r)
	if !ok {
		return
	}
	out, err := h.queries.GetFinding(r.Context(), id, r.URL.Query().Get("context_task"))
	respond(w, 200, out, err)
}

func (h *Handler) FindingLineage(w http.ResponseWriter, r *http.Request) {
	id, ok := findingID(w, r)
	if !ok {
		return
	}
	out, err := h.queries.FindingLineage(r.Context(), id)
	respond(w, 200, out, err)
}

func (h *Handler) PatchFinding(w http.ResponseWriter, r *http.Request) {
	id, ok := findingID(w, r)
	if !ok {
		return
	}
	var body struct {
		Status    *string `json:"status"`
		Severity  *string `json:"severity"`
		Name      *string `json:"name"`
		VulnClass *string `json:"vulnclass"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]string{"error": "bad json: " + err.Error()})
		return
	}
	out, err := h.queries.PatchFinding(r.Context(), id, dto.FindingPatch{Status: body.Status, Severity: body.Severity, Name: body.Name, VulnClass: body.VulnClass})
	respond(w, 200, out, err)
}

func (h *Handler) DeleteFinding(w http.ResponseWriter, r *http.Request) {
	id, ok := findingID(w, r)
	if !ok {
		return
	}
	err := h.queries.DeleteFinding(r.Context(), id)
	respond(w, 200, map[string]any{"deleted": true, "id": id}, err)
}

func (h *Handler) FindingRetests(w http.ResponseWriter, r *http.Request) {
	if err := h.queries.FindingsReady(r.Context()); err != nil {
		writeError(w, err)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, 400, map[string]string{"error": "bad finding id"})
		return
	}
	out, err := h.queries.FindingRetests(r.Context(), id)
	respond(w, 200, map[string]any{"retests": out}, err)
}

func (h *Handler) ActiveFindingRetests(w http.ResponseWriter, r *http.Request) {
	out, err := h.queries.ActiveFindingRetests(r.Context())
	respond(w, 200, map[string]any{"retests": out}, err)
}

func (h *Handler) ExportFindings(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	in := dto.FindingExportQuery{Scope: q.Get("scope"), Format: q.Get("format"), Filter: findingFilterFromQuery(q)}
	if in.Scope == "selected" {
		for _, part := range strings.Split(q.Get("ids"), ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			id, err := strconv.ParseInt(part, 10, 64)
			if err != nil || id <= 0 {
				writeJSON(w, 400, map[string]string{"error": "bad finding id: " + part})
				return
			}
			in.IDs = append(in.IDs, id)
		}
	}
	out, err := h.queries.ExportFindings(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	defer h.queries.CloseFindingDownload(out.ID)
	w.Header().Set("Content-Type", out.ContentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, out.Filename))
	reader := findingDownloadReader{ctx: r.Context(), queries: h.queries, id: out.ID}
	if out.Range {
		http.ServeContent(w, r, "findings.zip", out.Modified, reader)
	} else {
		_, _ = io.Copy(w, reader)
	}
}

type findingDownloadReader struct {
	ctx     context.Context
	queries component.ExplorationFindings
	id      uint64
}

func (r findingDownloadReader) Read(p []byte) (int, error) {
	data, err := r.queries.ReadFindingDownload(r.ctx, r.id, len(p))
	return copy(p, data), err
}

func (r findingDownloadReader) Seek(offset int64, whence int) (int64, error) {
	return r.queries.SeekFindingDownload(r.ctx, r.id, offset, whence)
}
