package taskarchive

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
)

// Stage represents reversible changes until the corresponding database commit.
type Stage interface {
	Commit() error
	Rollback() error
}

type Package struct {
	Path, SHA256                 string
	OriginalSize, CompressedSize int64
}

// Store manages packages, extracted payloads and journals under one data directory.
type Store interface {
	RecoverStages(db.TaskArchiveStore) error
	RecoverRestoreStages(db.TaskArchiveStore, db.TaskStore) error
	RecoverDeletePackages(db.TaskArchiveStore) error

	StageFiles(archiveID int64, taskID string, explorationID int64) (payload string, stage Stage, err error)
	CreateRecords(payload string) (*os.File, error)
	WritePackage(archiveID int64, payload string, snapshot *dto.TaskArchiveSnapshot) (Package, error)

	ValidatePath(path string) error
	Extract(archiveID int64, path, checksum string) (dir string, snapshot *dto.TaskArchiveSnapshot, cleanup func(), err error)
	OpenRecords(dir string) (*os.File, error)
	InstallFiles(dir, taskID string, archiveID int64) (Stage, error)
	StageDelete(path string, archiveID int64) (Stage, error)
	RemovePackage(path string) error
}

type store struct{ dir string }

func New(dir string) Store { return &store{dir: dir} }

func (s *store) StageFiles(archiveID int64, taskID string, explorationID int64) (string, Stage, error) {
	stage, err := StageFiles(s.dir, archiveID, taskID, explorationID)
	if err != nil {
		return "", nil, err
	}
	return stage.PayloadDir(), stage, nil
}

func (s *store) CreateRecords(payload string) (*os.File, error) {
	path := filepath.Join(payload, filepath.FromSlash(dto.TaskArchiveLLMRecordsPath))
	if err := os.MkdirAll(filepath.Dir(path), archiveDirMode); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, archiveFileMode)
}

func (s *store) WritePackage(archiveID int64, payload string, snapshot *dto.TaskArchiveSnapshot) (Package, error) {
	if snapshot == nil {
		return Package{}, dto.ErrTaskArchiveFormatMismatch
	}
	path := Path(s.dir, archiveID, fmt.Sprint(snapshot.TaskID))
	original, compressed, checksum, err := WritePackage(path, payload, snapshot)
	return Package{Path: path, SHA256: checksum, OriginalSize: original, CompressedSize: compressed}, err
}

func (s *store) ValidatePath(path string) error { return ValidatePath(s.dir, path) }

// Extract keeps the payload available until the caller finishes installing it.
func (s *store) Extract(archiveID int64, path, checksum string) (string, *dto.TaskArchiveSnapshot, func(), error) {
	parent := filepath.Join(Root(s.dir), ".restore")
	if err := os.MkdirAll(parent, archiveDirMode); err != nil {
		return "", nil, nil, err
	}
	dir, err := os.MkdirTemp(parent, fmt.Sprintf("%d-", archiveID))
	if err != nil {
		return "", nil, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	if err := ExtractPackage(path, checksum, dir); err != nil {
		cleanup()
		return "", nil, nil, err
	}
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		cleanup()
		return "", nil, nil, err
	}
	var snapshot dto.TaskArchiveSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		cleanup()
		return "", nil, nil, err
	}
	return dir, &snapshot, cleanup, nil
}

func (s *store) OpenRecords(dir string) (*os.File, error) {
	return os.Open(filepath.Join(dir, filepath.FromSlash(dto.TaskArchiveLLMRecordsPath)))
}

func (s *store) InstallFiles(dir, taskID string, archiveID int64) (Stage, error) {
	return InstallFiles(s.dir, dir, taskID, archiveID)
}

func (s *store) RemovePackage(path string) error {
	if err := s.ValidatePath(path); err != nil {
		return err
	}
	return removeIfPresent(path)
}

type deletion struct {
	original, staged string
}

func (s *store) StageDelete(path string, archiveID int64) (Stage, error) {
	if err := s.ValidatePath(path); err != nil {
		return nil, err
	}
	staged, moved, err := StagePackageDelete(path, archiveID)
	if err != nil || !moved {
		return nil, err
	}
	return &deletion{original: path, staged: staged}, nil
}

func (d *deletion) Rollback() error { return os.Rename(d.staged, d.original) }
func (d *deletion) Commit() error   { return removeIfPresent(d.staged) }

func removeIfPresent(path string) error {
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
