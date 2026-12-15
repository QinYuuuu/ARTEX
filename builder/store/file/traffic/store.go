package traffic

import (
	"os"
	"path/filepath"
)

type store struct{ dir string }

// New uses the recorder's traffic directory and owns no background resources.
func New(dir string) Store { return &store{dir: dir} }

func (s *store) Prepare() error {
	for _, d := range []string{filepath.Join(s.dir, "_blobs"), filepath.Join(s.dir, "_ca")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return nil
}

// IndexBytes is the index's real footprint on disk: the database plus its
// write-ahead log and shared-memory file, since those are what an operator sees
// the data directory holding.
func (s *store) IndexBytes() int64 {
	base := filepath.Join(s.dir, "_index", "index.sqlite")
	var total int64
	for _, p := range []string{base, base + "-wal", base + "-shm"} {
		if st, err := os.Stat(p); err == nil {
			total += st.Size()
		}
	}
	return total
}
