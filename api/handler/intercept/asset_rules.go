package intercept

import (
	"net/http"

	"github.com/Autumn-27/artex/common/dto"
)

func (h *Handler) assetsReady(w http.ResponseWriter, r *http.Request) bool {
	if err := h.assets.Ready(r.Context()); err != nil {
		writeError(w, err)
		return false
	}
	return true
}
func (h *Handler) ListAssetRules(w http.ResponseWriter, r *http.Request) {
	v, err := h.assets.ListRules(r.Context())
	respond(w, map[string]any{"rules": v}, err)
}
func (h *Handler) CreateAssetRule(w http.ResponseWriter, r *http.Request) {
	if !h.assetsReady(w, r) {
		return
	}
	var in dto.AssetInterceptRuleInput
	if !decode(w, r, &in) {
		return
	}
	v, err := h.assets.CreateRule(r.Context(), in)
	respond(w, v, err)
}
func (h *Handler) UpdateAssetRule(w http.ResponseWriter, r *http.Request) {
	if !h.assetsReady(w, r) {
		return
	}
	id, ok := pathID(w, r, "rule", false)
	if !ok {
		return
	}
	var in dto.AssetInterceptRuleInput
	if !decode(w, r, &in) {
		return
	}
	v, err := h.assets.UpdateRule(r.Context(), id, in)
	respond(w, v, err)
}
func (h *Handler) DeleteAssetRule(w http.ResponseWriter, r *http.Request) {
	if !h.assetsReady(w, r) {
		return
	}
	id, ok := pathID(w, r, "rule", false)
	if !ok {
		return
	}
	err := h.assets.DeleteRule(r.Context(), id)
	respond(w, map[string]any{"deleted": id}, err)
}
func (h *Handler) ToggleAssetRule(w http.ResponseWriter, r *http.Request) {
	if !h.assetsReady(w, r) {
		return
	}
	id, ok := pathID(w, r, "rule", false)
	if !ok {
		return
	}
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if !decode(w, r, &in) {
		return
	}
	err := h.assets.ToggleRule(r.Context(), id, in.Enabled)
	respond(w, map[string]any{"ok": true, "enabled": in.Enabled}, err)
}
