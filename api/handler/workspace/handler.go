// Package workspace implements the workspace file-manager HTTP protocol.
package workspace

import (
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	workspacecomponent "github.com/Autumn-27/artex/component/workspace"
)

const maxUpload = 512 << 20

type Handler struct{ workspace component.Workspace }

func New(workDir string) *Handler {
	return &Handler{workspace: workspacecomponent.New(workDir)}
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

func respond(w http.ResponseWriter, value any, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}

func decode(w http.ResponseWriter, r *http.Request, value any) bool {
	if err := json.NewDecoder(r.Body).Decode(value); err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, err.Error()))
		return false
	}
	return true
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	out, err := h.workspace.List(r.Context(), r.URL.Query().Get("path"))
	respond(w, out, err)
}

func (h *Handler) Read(w http.ResponseWriter, r *http.Request) {
	out, err := h.workspace.Read(r.Context(), r.URL.Query().Get("path"))
	respond(w, out, err)
}

func (h *Handler) Write(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if !decode(w, r, &in) {
		return
	}
	path, err := h.workspace.Write(r.Context(), in.Path, in.Content)
	respond(w, map[string]any{"ok": true, "path": path}, err)
}

func (h *Handler) Mkdir(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path string `json:"path"`
	}
	if !decode(w, r, &in) {
		return
	}
	path, err := h.workspace.Mkdir(r.Context(), in.Path)
	respond(w, map[string]any{"ok": true, "path": path}, err)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	err := h.workspace.Delete(r.Context(), r.URL.Query().Get("path"))
	respond(w, map[string]any{"ok": true}, err)
}

func (h *Handler) Download(w http.ResponseWriter, r *http.Request) {
	file, err := h.workspace.Download(r.Context(), r.URL.Query().Get("path"))
	if err != nil {
		writeError(w, err)
		return
	}
	// RFC 5987 preserves non-ASCII names alongside the plain filename fallback.
	name := strings.NewReplacer("\"", "", "\\", "", "\n", "", "\r", "").Replace(file.Name)
	w.Header().Set("Content-Disposition", "attachment; filename=\""+name+"\"; filename*=UTF-8''"+url.PathEscape(file.Name))
	http.ServeFile(w, r, file.Path)
}

func (h *Handler) Upload(w http.ResponseWriter, r *http.Request) {
	directory, err := h.workspace.PrepareUpload(r.Context(), r.URL.Query().Get("path"))
	if err != nil {
		writeError(w, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload)
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, "解析上传失败或超出大小限制："+err.Error()))
		return
	}
	files := r.MultipartForm.File["file"]
	if len(files) == 0 {
		writeError(w, apperrors.New(apperrors.Invalid, "缺少上传文件(表单字段 file)"))
		return
	}
	saved := 0
	for _, header := range files {
		ok, err := h.savePart(r, directory, header)
		if err != nil {
			writeError(w, err)
			return
		}
		if ok {
			saved++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"uploaded": saved})
}

// savePart keeps multipart handles at the HTTP boundary. Each request-owned
// temporary file is removed immediately after the component has consumed it.
func (h *Handler) savePart(r *http.Request, directory string, header *multipart.FileHeader) (bool, error) {
	src, err := header.Open()
	if err != nil {
		return false, err
	}
	defer src.Close()
	tmp, err := os.CreateTemp("", "artex-workspace-upload-*")
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name())
	_, copyErr := io.Copy(tmp, src)
	closeErr := tmp.Close()
	if copyErr != nil {
		return false, copyErr
	}
	if closeErr != nil {
		return false, closeErr
	}
	return h.workspace.SaveUpload(r.Context(), directory, dto.WorkspaceUploadFile{Name: header.Filename, TempPath: tmp.Name()})
}
