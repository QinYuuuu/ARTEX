// Package tasktemplate implements the task template HTTP protocol.
package tasktemplate

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/api/httpbase"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	templatecomponent "github.com/Autumn-27/artex/component/tasktemplate"
	"github.com/Autumn-27/artex/config"
)

const maxRequestBytes = 512 << 10

type Handler struct{ templates component.TaskTemplates }

func New(cfg *config.Config) (*Handler, error) {
	templates, err := templatecomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{templates: templates}, nil
}

func writeJSON(w http.ResponseWriter, status int, out any) {
	httpbase.WriteJSON(w, status, out)
}

func writeErr(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func respond(w http.ResponseWriter, status int, out any, err error) {
	if err == nil {
		writeJSON(w, status, out)
		return
	}
	httpbase.WriteError(w, err, apperrors.Invalid, apperrors.NotFound, apperrors.Unavailable, apperrors.Conflict)
}

// Keep the HTTP type name for compatible JSON decoding error messages.
type taskInterceptRuleReq dto.TaskAssetInterceptRuleInput

// Text nulls behave like omitted text; the optional fields also track presence.
type taskTemplateRequest struct {
	Name           *string                `json:"name"`
	Description    *string                `json:"description"`
	Goal           *string                `json:"goal"`
	CategoryID     *int64                 `json:"category_id"`
	InterceptRules []taskInterceptRuleReq `json:"intercept_rules"`
}

func decodeRequest(w http.ResponseWriter, r *http.Request) (dto.TaskTemplatePatch, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "请求正文过大")
		} else {
			writeErr(w, http.StatusBadRequest, err.Error())
		}
		return dto.TaskTemplatePatch{}, false
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return dto.TaskTemplatePatch{}, false
	}
	var req taskTemplateRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return dto.TaskTemplatePatch{}, false
	}
	var rules []dto.TaskAssetInterceptRuleInput
	if req.InterceptRules != nil {
		rules = make([]dto.TaskAssetInterceptRuleInput, len(req.InterceptRules))
		for i, rule := range req.InterceptRules {
			rules[i] = dto.TaskAssetInterceptRuleInput(rule)
		}
	}
	_, categoryPresent := raw["category_id"]
	_, rulesPresent := raw["intercept_rules"]
	return dto.TaskTemplatePatch{
		Name: req.Name, Description: req.Description, Goal: req.Goal,
		CategoryID: req.CategoryID, InterceptRules: rules,
		SetCategoryID: categoryPresent, SetInterceptRules: rulesPresent,
	}, true
}

func (h *Handler) ready(w http.ResponseWriter, r *http.Request) bool {
	if err := h.templates.Ready(r.Context()); err != nil {
		respond(w, 0, nil, err)
		return false
	}
	return true
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad task template id")
		return 0, false
	}
	return id, true
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	templates, err := h.templates.List(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": templates})
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	req, ok := decodeRequest(w, r)
	if !ok {
		return
	}
	template, err := h.templates.Create(r.Context(), dto.TaskTemplateInput{
		Name: stringValue(req.Name), Description: stringValue(req.Description), Goal: stringValue(req.Goal),
		CategoryID: req.CategoryID, InterceptRules: req.InterceptRules,
	})
	respond(w, http.StatusCreated, template, err)
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	req, ok := decodeRequest(w, r)
	if !ok {
		return
	}
	template, err := h.templates.Update(r.Context(), id, req)
	respond(w, http.StatusOK, template, err)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	err := h.templates.Delete(r.Context(), id)
	respond(w, http.StatusOK, map[string]int64{"deleted": id}, err)
}
