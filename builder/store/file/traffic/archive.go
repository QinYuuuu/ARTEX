package traffic

import (
	"fmt"
	"os"
	"path/filepath"
)

// PrepareArchive runs before the recorder takes its snapshot lock.
func (s *store) PrepareArchive(dir string) error {
	return os.MkdirAll(filepath.Join(dir, "blobs"), 0o700)
}

func (s *store) ReadManifest(dir string) ([]byte, error) {
	return os.ReadFile(filepath.Join(dir, "traffic.json"))
}

func (s *store) WriteManifest(dir string, raw []byte) error {
	return os.WriteFile(filepath.Join(dir, "traffic.json"), raw, 0o600)
}

func (s *store) ExportBlobs(dir string, hashes []string) error {
	dest := filepath.Join(dir, "blobs")
	for _, hash := range hashes {
		if !blobHashRe.MatchString(hash) {
			return fmt.Errorf("invalid archived traffic blob %q", hash)
		}
		source, err := s.blobPath(hash)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(source)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dest, hash+".bin"), data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func (s *store) ImportBlobs(dir string, hashes []string) error {
	for _, hash := range hashes {
		if !blobHashRe.MatchString(hash) {
			return fmt.Errorf("invalid archived traffic blob %q", hash)
		}
		data, err := os.ReadFile(filepath.Join(dir, "blobs", hash+".bin"))
		if err != nil {
			return err
		}
		if hashBody(data) != hash {
			return fmt.Errorf("traffic blob checksum mismatch: %s", hash)
		}
		if err := s.installBlob(hash, data); err != nil {
			return err
		}
	}
	return nil
}
