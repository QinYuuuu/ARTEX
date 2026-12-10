// Package skill implements the skill management HTTP protocol.
package skill

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	skillcomponent "github.com/Autumn-27/artex/component/skill"
	"github.com/Autumn-27/artex/config"
)

const maxSkillZipBytes = 20 << 20

type Handler struct{ skills component.Skill }

func New(cfg *config.Config) (*Handler, error) {
	service, err := skillcomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{skills: service}, nil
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
		case apperrors.Conflict:
			status = http.StatusConflict
		case apperrors.Unavailable:
			status = http.StatusServiceUnavailable
		}
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func decode(w http.ResponseWriter, r *http.Request, value any) bool {
	if err := json.NewDecoder(r.Body).Decode(value); err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, err.Error()))
		return false
	}
	return true
}

func (h *Handler) writable(w http.ResponseWriter, r *http.Request) bool {
	if err := h.skills.CheckWrite(r.Context()); err != nil {
		writeError(w, err)
		return false
	}
	return true
}

func (h *Handler) named(w http.ResponseWriter, r *http.Request) bool {
	if err := h.skills.CheckName(r.Context(), r.PathValue("name")); err != nil {
		writeError(w, err)
		return false
	}
	return true
}

func respond(w http.ResponseWriter, status int, value any, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, status, value)
}

func (h *Handler) GitStatus(w http.ResponseWriter, r *http.Request) {
	out, err := h.skills.GitStatus(r.Context())
	respond(w, 200, out, err)
}

func (h *Handler) GitSync(w http.ResponseWriter, r *http.Request) {
	out, err := h.skills.GitSync(r.Context())
	respond(w, 202, out, err)
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	out, err := h.skills.List(r.Context())
	respond(w, 200, out, err)
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	if !h.writable(w, r) {
		return
	}
	var in dto.SkillCreate
	if !decode(w, r, &in) {
		return
	}
	name, err := h.skills.Create(r.Context(), in)
	respond(w, 201, map[string]any{"name": name}, err)
}

func (h *Handler) Upload(w http.ResponseWriter, r *http.Request) {
	if !h.writable(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxSkillZipBytes)
	file, hdr, err := r.FormFile("file")
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	if err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, "缺少上传文件(表单字段 file)或超出大小限制"))
		return
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, err.Error()))
		return
	}
	out, err := h.skills.Upload(r.Context(), dto.SkillUpload{Filename: hdr.Filename, Data: data, Overwrite: r.URL.Query().Get("overwrite") == "true"})
	respond(w, 201, out, err)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	err := h.skills.Delete(r.Context(), name)
	respond(w, 200, map[string]any{"deleted": name}, err)
}

func (h *Handler) Missing(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	out, err := h.skills.Missing(r.Context(), limit)
	respond(w, 200, map[string]any{"missing": out}, err)
}

func (h *Handler) Usage(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	out, err := h.skills.Usage(r.Context(), r.PathValue("name"), limit)
	respond(w, 200, map[string]any{"calls": out}, err)
}

func (h *Handler) UpdateMeta(w http.ResponseWriter, r *http.Request) {
	if !h.writable(w, r) || !h.named(w, r) {
		return
	}
	var in dto.SkillMeta
	if !decode(w, r, &in) {
		return
	}
	err := h.skills.UpdateMeta(r.Context(), r.PathValue("name"), in)
	respond(w, 200, map[string]any{"ok": true}, err)
}

func (h *Handler) CreateDir(w http.ResponseWriter, r *http.Request) {
	if !h.writable(w, r) || !h.named(w, r) {
		return
	}
	var in struct {
		Path string `json:"path"`
	}
	if !decode(w, r, &in) {
		return
	}
	dir, err := h.skills.CreateDir(r.Context(), r.PathValue("name"), in.Path)
	respond(w, 201, map[string]any{"dir": dir}, err)
}

func (h *Handler) ListFiles(w http.ResponseWriter, r *http.Request) {
	out, err := h.skills.ListFiles(r.Context(), r.PathValue("name"))
	respond(w, 200, map[string]any{"files": out}, err)
}

func (h *Handler) ReadFile(w http.ResponseWriter, r *http.Request) {
	out, err := h.skills.ReadFile(r.Context(), r.PathValue("name"), r.PathValue("file"))
	respond(w, 200, out, err)
}

func (h *Handler) WriteFile(w http.ResponseWriter, r *http.Request) {
	if !h.writable(w, r) {
		return
	}
	if err := h.skills.CheckFile(r.Context(), r.PathValue("name"), r.PathValue("file")); err != nil {
		writeError(w, err)
		return
	}
	var in struct {
		Content string `json:"content"`
	}
	if !decode(w, r, &in) {
		return
	}
	err := h.skills.WriteFile(r.Context(), r.PathValue("name"), r.PathValue("file"), in.Content)
	respond(w, 200, map[string]any{"ok": true}, err)
}

func (h *Handler) DeletePath(w http.ResponseWriter, r *http.Request) {
	out, err := h.skills.DeletePath(r.Context(), r.PathValue("name"), r.PathValue("file"))
	respond(w, 200, map[string]any{"deleted": out}, err)
}
