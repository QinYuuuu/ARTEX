// Package intercept implements approval management and asset blocklist HTTP protocols.
package intercept

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	interceptcomponent "github.com/Autumn-27/artex/component/intercept"
	"github.com/Autumn-27/artex/config"
)

type Handler struct {
	intercept component.Intercept
	assets    component.AssetIntercept
	taskRules component.TaskAssetRules
}

func New(cfg *config.Config) (*Handler, error) {
	s, err := interceptcomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	assets, err := interceptcomponent.NewAssetRules(cfg)
	if err != nil {
		return nil, err
	}
	taskRules, err := interceptcomponent.NewTaskAssetRules(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{intercept: s, assets: assets, taskRules: taskRules}, nil
}
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func writeError(w http.ResponseWriter, err error) {
	status := 500
	var app *apperrors.Error
	if errors.As(err, &app) {
		switch app.Kind {
		case apperrors.Invalid:
			status = 400
		case apperrors.NotFound:
			status = 404
		case apperrors.Conflict:
			status = 409
		case apperrors.Gone:
			status = 410
		case apperrors.Unavailable:
			status = 503
		}
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
func respond(w http.ResponseWriter, v any, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, v)
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, err.Error()))
		return false
	}
	return true
}
func pathID(w http.ResponseWriter, r *http.Request, kind string, positive bool) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || (positive && id <= 0) {
		writeError(w, apperrors.New(apperrors.Invalid, "bad "+kind+" id"))
		return 0, false
	}
	return id, true
}
func (h *Handler) ready(w http.ResponseWriter, r *http.Request) bool {
	if err := h.intercept.Ready(r.Context()); err != nil {
		writeError(w, err)
		return false
	}
	return true
}
func (h *Handler) ListRules(w http.ResponseWriter, r *http.Request) {
	v, err := h.intercept.ListRules(r.Context())
	respond(w, map[string]any{"rules": v}, err)
}
func (h *Handler) CreateRule(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	var in dto.InterceptRuleInput
	if !decode(w, r, &in) {
		return
	}
	v, err := h.intercept.CreateRule(r.Context(), in)
	respond(w, v, err)
}
func (h *Handler) UpdateRule(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	id, ok := pathID(w, r, "rule", false)
	if !ok {
		return
	}
	var in dto.InterceptRuleInput
	if !decode(w, r, &in) {
		return
	}
	v, err := h.intercept.UpdateRule(r.Context(), id, in)
	respond(w, v, err)
}
func (h *Handler) DeleteRule(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	id, ok := pathID(w, r, "rule", false)
	if !ok {
		return
	}
	err := h.intercept.DeleteRule(r.Context(), id)
	respond(w, map[string]any{"deleted": id}, err)
}
func (h *Handler) ToggleRule(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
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
	err := h.intercept.ToggleRule(r.Context(), id, in.Enabled)
	respond(w, map[string]any{"ok": true, "enabled": in.Enabled}, err)
}
func (h *Handler) ListPending(w http.ResponseWriter, r *http.Request) {
	v, err := h.intercept.ListPending(r.Context())
	respond(w, map[string]any{"pending": v}, err)
}
func (h *Handler) GetOne(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	id, ok := pathID(w, r, "pending", false)
	if !ok {
		return
	}
	v, err := h.intercept.GetOne(r.Context(), id)
	respond(w, v, err)
}
func queryInt(r *http.Request, key string, fallback int) int {
	v, err := strconv.Atoi(r.URL.Query().Get(key))
	if err != nil {
		return fallback
	}
	return v
}
func (h *Handler) history(w http.ResponseWriter, r *http.Request, taskID string) {
	q := r.URL.Query()
	v, err := h.intercept.History(r.Context(), dto.InterceptQuery{TaskID: taskID, Page: queryInt(r, "page", 1), Size: queryInt(r, "size", 20), Paginated: q.Get("page") != "" || q.Get("size") != "", Filter: dto.InterceptApprovalFilter{Status: q.Get("status"), DecisionSource: q.Get("decision_source")}})
	respond(w, v, err)
}
func (h *Handler) History(w http.ResponseWriter, r *http.Request) { h.history(w, r, "") }
func (h *Handler) ListTaskItems(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	id := r.PathValue("taskID")
	if id == "" {
		writeError(w, apperrors.New(apperrors.Invalid, "bad task id"))
		return
	}
	h.history(w, r, id)
}
func (h *Handler) Detail(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	id, ok := pathID(w, r, "approval", true)
	if !ok {
		return
	}
	v, err := h.intercept.Detail(r.Context(), id)
	respond(w, v, err)
}
func (h *Handler) Execution(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	id, ok := pathID(w, r, "approval", true)
	if !ok {
		return
	}
	conversation, _ := strconv.ParseInt(r.URL.Query().Get("conversation"), 10, 64)
	v, err := h.intercept.Execution(r.Context(), id, conversation)
	respond(w, v, err)
}
func (h *Handler) Decide(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "pending", false)
	if !ok {
		return
	}
	var in struct {
		Decision string `json:"decision"`
	}
	if !decode(w, r, &in) {
		return
	}
	err := h.intercept.Decide(r.Context(), id, in.Decision)
	respond(w, map[string]any{"ok": true}, err)
}
func (h *Handler) GetToolConfig(w http.ResponseWriter, r *http.Request) {
	v, err := h.intercept.GetToolConfig(r.Context())
	respond(w, map[string]any{"enabled_tools": v}, err)
}
func (h *Handler) SetToolConfig(w http.ResponseWriter, r *http.Request) {
	var in struct {
		EnabledTools []string `json:"enabled_tools"`
	}
	if !decode(w, r, &in) {
		return
	}
	err := h.intercept.SetToolConfig(r.Context(), in.EnabledTools)
	respond(w, map[string]any{"ok": true}, err)
}
func (h *Handler) GetJudgeConfig(w http.ResponseWriter, r *http.Request) {
	v, err := h.intercept.GetJudgeConfig(r.Context())
	respond(w, v, err)
}
func (h *Handler) SetJudgeConfig(w http.ResponseWriter, r *http.Request) {
	var in dto.InterceptJudgeConfig
	if !decode(w, r, &in) {
		return
	}
	err := h.intercept.SetJudgeConfig(r.Context(), in)
	respond(w, map[string]any{"ok": true}, err)
}
func (h *Handler) JudgeUsage(w http.ResponseWriter, r *http.Request) {
	v, err := h.intercept.JudgeUsage(r.Context(), queryInt(r, "days", 30))
	respond(w, v, err)
}
