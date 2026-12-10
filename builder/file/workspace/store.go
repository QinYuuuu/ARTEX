// Package workspace provides filesystem persistence for the shared workspace.
package workspace

import (
	"io"
	"os"
	"path/filepath"
)

type Record struct {
	Name  string
	Dir   bool
	Size  int64
	MTime int64
}

type Store interface {
	Stat(string) (Record, error)
	List(string) ([]Record, error)
	Read(string) ([]byte, error)
	Write(string, []byte) error
	Mkdir(string) error
	Remove(string) error
	SaveUpload(string, string) error
}

type store struct{}

func New() Store { return &store{} }

func (s *store) Stat(path string) (Record, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Record{}, err
	}
	return Record{Name: info.Name(), Dir: info.IsDir(), Size: info.Size(), MTime: info.ModTime().UnixMilli()}, nil
}

func (s *store) List(path string) ([]Record, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	out := make([]Record, 0, len(entries))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}
		out = append(out, Record{Name: entry.Name(), Dir: entry.IsDir(), Size: info.Size(), MTime: info.ModTime().UnixMilli()})
	}
	return out, nil
}

func (s *store) Read(path string) ([]byte, error) { return os.ReadFile(path) }

func (s *store) Write(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func (s *store) Mkdir(path string) error  { return os.MkdirAll(path, 0o755) }
func (s *store) Remove(path string) error { return os.RemoveAll(path) }

// SaveUpload preserves sequential overwrite and partial-write behavior.
func (s *store) SaveUpload(source, destination string) error {
	src, err := os.Open(source)
	if err != nil {
		return err
	}
	defer src.Close()
	out, err := os.Create(destination)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, src)
	return err
}
