package finding

import (
	"io"
	"os"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
)

// Store owns finding evidence files and report artifacts. Metadata locks and
// cross-storage ordering belong to the component. Copy, installation and
// collection must run under that lock when operating on shared evidence.
type Store interface {
	Preview(db.TrafficEvidenceSnapshot, string, int64, int64) (dto.FindingEvidencePreview, error)
	BuildZip(string, []*db.DBFinding, time.Time) error
	Markdown([]*db.DBFinding, time.Time) string
	CSV([]*db.DBFinding) []byte
	WriteBody(io.Reader, int64, string) (string, error)
	OpenBody(db.TrafficEvidenceSnapshot, string) (*os.File, int64, error)
	CopySnapshots([]db.TrafficEvidenceSnapshot, string) error
	InstallSnapshots([]db.TrafficEvidenceSnapshot, string) error
	Collect(time.Time, map[string]bool) error
}
