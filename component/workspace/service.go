// Package workspace owns workspace validation and file-manager use cases.
package workspace

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	filestore "github.com/Autumn-27/artex/builder/file/workspace"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
)

const maxRead = 2 << 20

type service struct {
	root  string
	store filestore.Store
}

// New captures the same resolved work directory used by the application.
// Construction neither creates directories nor starts background work.
func New(workDir string) component.Workspace {
	return &service{root: filepath.Clean(workDir), store: filestore.New()}
}

// resolve preserves the existing lexical normalization of rooted paths.
func (s *service) resolve(rel string) (string, error) {
	rel = strings.TrimPrefix(strings.TrimSpace(rel), "/")
	abs := filepath.Clean(filepath.Join(s.root, filepath.Clean("/"+rel)))
	if abs != s.root && !strings.HasPrefix(abs, s.root+string(os.PathSeparator)) {
		return "", apperrors.New(apperrors.Invalid, "非法路径")
	}
	return abs, nil
}

func (s *service) relative(abs string) string {
	rel, err := filepath.Rel(s.root, abs)
	if err != nil || rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}

func (s *service) List(_ context.Context, path string) (dto.WorkspaceList, error) {
	abs, err := s.resolve(path)
	if err != nil {
		return dto.WorkspaceList{}, err
	}
	info, err := s.store.Stat(abs)
	if err != nil {
		return dto.WorkspaceList{}, apperrors.New(apperrors.NotFound, "路径不存在")
	}
	if !info.Dir {
		return dto.WorkspaceList{}, apperrors.New(apperrors.Invalid, "不是目录")
	}
	entries, err := s.store.List(abs)
	if err != nil {
		return dto.WorkspaceList{}, err
	}
	out := make([]dto.WorkspaceEntry, 0, len(entries))
	for _, entry := range entries {
		out = append(out, dto.WorkspaceEntry{Name: entry.Name, Path: s.relative(filepath.Join(abs, entry.Name)), Dir: entry.Dir, Size: entry.Size, MTime: entry.MTime})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return dto.WorkspaceList{Path: s.relative(abs), Entries: out}, nil
}

func (s *service) Read(_ context.Context, path string) (dto.WorkspaceRead, error) {
	abs, err := s.resolve(path)
	if err != nil {
		return dto.WorkspaceRead{}, err
	}
	info, err := s.store.Stat(abs)
	if err != nil {
		return dto.WorkspaceRead{}, apperrors.New(apperrors.NotFound, "文件不存在")
	}
	if info.Dir {
		return dto.WorkspaceRead{}, apperrors.New(apperrors.Invalid, "是目录，不能作为文件读取")
	}
	out := dto.WorkspaceRead{Path: s.relative(abs), Size: info.Size}
	if info.Size > maxRead {
		out.Binary, out.TooLarge = true, true
		return out, nil
	}
	data, err := s.store.Read(abs)
	if err != nil {
		return dto.WorkspaceRead{}, err
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		out.Binary = true
	} else {
		content := string(data)
		out.Content = &content
	}
	return out, nil
}

func (s *service) mutationPath(path string) (string, error) {
	abs, err := s.resolve(path)
	if err != nil || abs == s.root {
		return "", apperrors.New(apperrors.Invalid, "非法路径")
	}
	return abs, nil
}

func (s *service) Write(_ context.Context, path, content string) (string, error) {
	abs, err := s.mutationPath(path)
	if err != nil {
		return "", err
	}
	if info, err := s.store.Stat(abs); err == nil && info.Dir {
		return "", apperrors.New(apperrors.Invalid, "目标是目录")
	}
	if err := s.store.Write(abs, []byte(content)); err != nil {
		return "", err
	}
	return s.relative(abs), nil
}

func (s *service) Mkdir(_ context.Context, path string) (string, error) {
	abs, err := s.mutationPath(path)
	if err != nil {
		return "", err
	}
	if err := s.store.Mkdir(abs); err != nil {
		return "", err
	}
	return s.relative(abs), nil
}

func (s *service) Delete(_ context.Context, path string) error {
	abs, err := s.resolve(path)
	if err != nil {
		return err
	}
	if abs == s.root {
		return apperrors.New(apperrors.Invalid, "不能删除工作区根目录")
	}
	if _, err := s.store.Stat(abs); err != nil {
		return apperrors.New(apperrors.NotFound, "路径不存在")
	}
	return s.store.Remove(abs)
}

func (s *service) Download(_ context.Context, path string) (dto.WorkspaceDownload, error) {
	abs, err := s.resolve(path)
	if err != nil {
		return dto.WorkspaceDownload{}, err
	}
	info, err := s.store.Stat(abs)
	if err != nil || info.Dir {
		return dto.WorkspaceDownload{}, apperrors.New(apperrors.NotFound, "文件不存在")
	}
	return dto.WorkspaceDownload{Path: abs, Name: filepath.Base(abs)}, nil
}

// PrepareUpload checks the directory before the API decodes multipart data.
func (s *service) PrepareUpload(_ context.Context, path string) (string, error) {
	abs, err := s.resolve(path)
	if err != nil {
		return "", err
	}
	info, err := s.store.Stat(abs)
	if err != nil || !info.Dir {
		return "", apperrors.New(apperrors.Invalid, "目标目录不存在")
	}
	return s.relative(abs), nil
}

func (s *service) SaveUpload(_ context.Context, directory string, file dto.WorkspaceUploadFile) (bool, error) {
	name := filepath.Base(file.Name)
	if name == "" || name == "." || name == ".." {
		return false, nil
	}
	dest, err := s.resolve(filepath.Join(directory, name))
	if err != nil {
		return false, nil
	}
	if err := s.store.SaveUpload(file.TempPath, dest); err != nil {
		return false, err
	}
	return true, nil
}
