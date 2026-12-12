// Package chat owns filesystem operations for chat attachments.
package chat

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type Store interface {
	Mkdir(string) error
	SaveUpload(directory, name, source string) (string, error)
}

type store struct{}

func New() Store { return &store{} }

func (s *store) Mkdir(directory string) error { return os.MkdirAll(directory, 0o755) }

// SaveUpload preserves sequential collision naming and partial-write behavior.
// The request owns source and removes it after this call.
func (s *store) SaveUpload(directory, name, source string) (string, error) {
	dest := uniqueUploadPath(directory, name)
	src, err := os.Open(source)
	if err != nil {
		return "", err
	}
	defer src.Close()
	out, err := os.Create(dest)
	if err != nil {
		return "", err
	}
	defer out.Close()
	if _, err := io.Copy(out, src); err != nil {
		return "", err
	}
	return dest, nil
}

// uniqueUploadPath returns dir/name, or dir/name-1, dir/name-2… when it already exists,
// so re-uploading the same filename never clobbers a prior attachment.
func uniqueUploadPath(dir, name string) string {
	dest := filepath.Join(dir, name)
	if _, err := os.Stat(dest); os.IsNotExist(err) {
		return dest
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 1; ; i++ {
		cand := filepath.Join(dir, fmt.Sprintf("%s-%d%s", stem, i, ext))
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			return cand
		}
	}
}
