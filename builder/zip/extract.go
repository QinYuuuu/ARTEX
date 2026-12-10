package zip

import (
	"io"
	"os"
	"path/filepath"
	"strings"

	apperrors "github.com/Autumn-27/artex/common/errors"
)

const (
	MaxTotalBytes = 100 << 20
	MaxEntries    = 4000
	MaxFileBytes  = maxSkillFileBytes
)

// Extract writes files under destination. The caller owns staging and publication.
// Paths must remain within destination even when a caller bypasses business validation.
func Extract(destination, prefix string, archive []Entry) (int, error) {
	var total int64
	entries := 0
	for _, e := range archive {
		f := e.File
		// only files under the skill root; skip anything outside it.
		if prefix != "" && !strings.HasPrefix(e.Name, prefix) {
			continue
		}
		rel := strings.TrimPrefix(e.Name, prefix)
		if rel == "" {
			continue
		}
		clean := filepath.Clean(rel)
		if !filepath.IsLocal(clean) {
			return 0, apperrors.New(apperrors.Invalid, "压缩包含非法路径 "+e.Name)
		}
		if entries++; entries > MaxEntries {
			return 0, apperrors.New(apperrors.Invalid, "压缩包文件过多")
		}
		if f.UncompressedSize64 > maxSkillFileBytes {
			return 0, apperrors.New(apperrors.Invalid, "文件过大："+rel)
		}
		dst := filepath.Join(destination, clean)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return 0, err
		}
		rc, err := f.Open()
		if err != nil {
			return 0, err
		}
		out, err := os.Create(dst)
		if err != nil {
			rc.Close()
			return 0, err
		}
		n, err := io.Copy(out, io.LimitReader(rc, maxSkillFileBytes+1))
		out.Close()
		rc.Close()
		if err != nil {
			return 0, err
		}
		total += n
		if total > MaxTotalBytes {
			return 0, apperrors.New(apperrors.Invalid, "压缩包解压后过大")
		}
	}

	return entries, nil
}
