// Package exploration owns live activity fan-out, the per-application
// exploration environment and open downloads.
package exploration

import (
	"context"
	"io"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
)

// ChatAvailability reports whether a model is ready for one agent role and,
// when it is not, the user-facing reason. The model runtime implements it
// without exposing its agent cache or providers to this package.
type ChatAvailability interface {
	ChatAvailable(key string) bool
	ChatUnavailableReason() string
}

// Stream is the live activity fan-out. Subscribers receive rows appended by the
// publisher, and Publish re-fans an already-committed row without persisting it.
type Stream interface {
	Subscribe(string) (<-chan db.Activity, func())
	Publish(string, db.Activity)
}

// Evidence captures immutable request and response bodies under the database
// evidence lock, then the traffic recorder lock. Reads pin the binding until
// its preview has been copied.
type Evidence interface {
	Record(context.Context, dto.RecordFindingInput, []dto.TrafficRef) (*dto.RecordedFinding, error)
	Bind(context.Context, int64, []dto.TrafficRef) (*dto.FindingTraffic, error)
	PreviewBinding(context.Context, int64, int64, string, int64, int64) (string, dto.FindingEvidencePreview, error)
}

// Downloads manages evidence files and temporary finding exports.
type Downloads interface {
	// Open takes ownership of the file handle and leaves the source on disk.
	Open(context.Context, io.ReadSeekCloser) uint64
	// BeginExport reserves a temporary directory. Close the ID on preparation
	// failure. OpenExport attaches request cancellation once staging is done.
	BeginExport() (id uint64, dir string, err error)
	OpenExport(ctx context.Context, id uint64, name string) (size int64, err error)
	Read(context.Context, uint64, int) ([]byte, error)
	Seek(context.Context, uint64, int64, int) (int64, error)
	Close(uint64)
}
