package chat

import (
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

const maxChatUpload = 128 << 20

func (h *Handler) Upload(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	target, err := h.chat.PrepareUpload(r.Context(), query.Get("scope"), query.Get("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	defer h.chat.FinishUpload(r.Context(), target)
	r.Body = http.MaxBytesReader(w, r.Body, maxChatUpload)
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeError(w, apperrors.New(apperrors.Invalid, "解析上传失败或超出大小限制: "+err.Error()))
		return
	}
	files := r.MultipartForm.File["file"]
	if len(files) == 0 {
		writeError(w, apperrors.New(apperrors.Invalid, "缺少上传文件(表单字段 file)"))
		return
	}
	out := make([]dto.ChatAttachment, 0, len(files))
	for _, header := range files {
		name := filepath.Base(header.Filename)
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
			continue
		}
		attachment, err := h.savePart(r, target, header, name)
		if err != nil {
			writeError(w, fmt.Errorf("保存失败: %w", err))
			return
		}
		out = append(out, attachment)
	}
	writeJSON(w, http.StatusOK, map[string]any{"attachments": out})
}

// savePart decodes each multipart part to a request-owned temporary file. This
// keeps multipart handles in the API and bounds memory even for disk-spilled parts.
func (h *Handler) savePart(r *http.Request, target dto.ChatUploadTarget, header *multipart.FileHeader, name string) (dto.ChatAttachment, error) {
	src, err := header.Open()
	if err != nil {
		return dto.ChatAttachment{}, err
	}
	defer src.Close()
	tmp, err := os.CreateTemp("", "artex-chat-upload-*")
	if err != nil {
		return dto.ChatAttachment{}, err
	}
	defer os.Remove(tmp.Name())
	_, copyErr := io.Copy(tmp, src)
	closeErr := tmp.Close()
	if copyErr != nil {
		return dto.ChatAttachment{}, copyErr
	}
	if closeErr != nil {
		return dto.ChatAttachment{}, closeErr
	}
	return h.chat.SaveUpload(r.Context(), target, dto.ChatUploadFile{Name: name, Size: header.Size, TempPath: tmp.Name()})
}
