// Package traffic stores recording files under one traffic directory.
// Callers own the writer lock and coordinate these operations with the index.
package traffic

import "io"

// Reader grants access to captured data without allowing writes or collection.
type Reader interface {
	OpenBlob(hash string) (io.ReadCloser, int64, error)
	ReadBlobRange(hash string, offset, length int64) ([]byte, int64, error)
	ReadLegacyRequest(path string) ([]byte, error)
	ReadLegacyResponse(path string) ([]byte, error)
}

type Store interface {
	Prepare() error
	IndexBytes() int64

	Reader
	OpenLegacyRequest(path string) (io.ReadCloser, error)
	OpenLegacyResponse(path string) (io.ReadCloser, error)
	WriteBlob(body []byte) (string, error)
	LegacyBlobRefs(refs map[string]struct{}) error
	CollectBlobs(refs map[string]struct{}) error

	StageHosts(hosts []string, recovery *Recovery) (DeleteStage, error)
	AllHostTrees() ([]string, error)
	StageAll(trees []string) (DeleteStage, error)
	PendingStages() ([]PendingStage, error)

	PrepareArchive(dir string) error
	WriteManifest(dir string, raw []byte) error
	ReadManifest(dir string) ([]byte, error)
	ExportBlobs(dir string, hashes []string) error
	ImportBlobs(dir string, hashes []string) error
}

// A non-nil stage must be finalized, including after a partial staging failure.
type DeleteStage interface {
	Commit() error
	Rollback() error
}

// Recovery records the exact hosts whose index deletion may need replay.
type Recovery struct {
	ArchiveID int64    `json:"archive_id,omitempty"`
	TaskID    int64    `json:"task_id,omitempty"`
	Hosts     []string `json:"hosts,omitempty"`
}

type PendingStage struct {
	Recovery
	Stage DeleteStage
}
