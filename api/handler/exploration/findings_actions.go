package exploration

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Autumn-27/artex/common/dto"
)

const (
	maxFindingDeepenBody = 32 << 10
	maxFindingRetestBody = 64 << 10
)

func (h *Handler) DeepenFinding(w http.ResponseWriter, r *http.Request) {
	id := int64(atoiDefault(r.PathValue("id"), 0))
	if id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad finding id"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFindingDeepenBody)
	var body struct {
		Description string `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "请求正文过大"})
		} else {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json: " + err.Error()})
		}
		return
	}
	out, err := h.queries.DeepenFinding(r.Context(), dto.FindingDeepen{FindingID: id, Description: body.Description})
	respond(w, http.StatusOK, out, err)
}

func (h *Handler) StartFindingRetest(w http.ResponseWriter, r *http.Request) {
	// Report a missing PostgreSQL source before parsing the request, matching the
	// availability precedence of the other findings mutations.
	if err := h.queries.FindingsReady(r.Context()); err != nil {
		writeError(w, err)
		return
	}
	id := int64(atoiDefault(r.PathValue("id"), 0))
	if id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad finding id"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFindingRetestBody)
	var body struct {
		Notes string `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "请求正文过大"})
		} else {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		}
		return
	}
	out, err := h.queries.StartFindingRetest(r.Context(), dto.FindingRetestStart{FindingID: id, Notes: body.Notes})
	if err != nil {
		writeError(w, err)
		return
	}
	code := http.StatusOK
	if out.Created {
		code = http.StatusAccepted
	}
	writeJSON(w, code, out)
}
