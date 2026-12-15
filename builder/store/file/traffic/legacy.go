package traffic

import (
	"errors"
	"io"
	"os"
	"path/filepath"
)

func (s *store) OpenLegacyRequest(path string) (io.ReadCloser, error) {
	return s.openLegacy(path, "request.http")
}

func (s *store) OpenLegacyResponse(path string) (io.ReadCloser, error) {
	return s.openLegacy(path, "response.http")
}

func (s *store) openLegacy(path, name string) (io.ReadCloser, error) {
	if !filepath.IsLocal(path) {
		return nil, errors.New("旧流量路径无效")
	}
	f, err := os.OpenInRoot(s.dir, filepath.Join(path, name))
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (s *store) ReadLegacyRequest(path string) ([]byte, error) {
	return readLegacy(s.OpenLegacyRequest(path))
}

func (s *store) ReadLegacyResponse(path string) ([]byte, error) {
	return readLegacy(s.OpenLegacyResponse(path))
}

func readLegacy(file io.ReadCloser, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(file)
}
