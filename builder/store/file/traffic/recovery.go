package traffic

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// PendingStages returns all recoverable stages even if other journals are
// corrupt. Directories without journals are left for manual inspection.
func (s *store) PendingStages() ([]PendingStage, error) {
	parent := filepath.Join(s.dir, "_delete_staging")
	entries, err := os.ReadDir(parent)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var stages []PendingStage
	var errs []error
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(parent, entry.Name())
		raw, err := os.ReadFile(filepath.Join(dir, journalName))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		pending, err := s.readStage(dir, raw)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		stages = append(stages, pending)
	}
	return stages, errors.Join(errs...)
}

func (s *store) readStage(dir string, raw []byte) (PendingStage, error) {
	var journal stageJournal
	if err := json.Unmarshal(raw, &journal); err != nil {
		return PendingStage{}, fmt.Errorf("读取流量暂存日志 %s: %w", dir, err)
	}
	if journal.Version != 1 {
		return PendingStage{}, fmt.Errorf("流量暂存日志 %s 的版本 %d 不受支持", dir, journal.Version)
	}
	stage := &deleteStage{dir: dir}
	for _, move := range journal.Moves {
		// Both layouts store only direct children. Do not replay arbitrary paths.
		if !directChild(s.dir, move.Source) || !validTree(filepath.Base(move.Source)) ||
			!directChild(dir, move.Staged) || filepath.Base(move.Staged) == journalName {
			return PendingStage{}, fmt.Errorf("流量暂存日志包含越界路径: %s", dir)
		}
		if _, err := os.Lstat(move.Staged); err == nil {
			stage.moves = append(stage.moves, move)
		} else if !os.IsNotExist(err) {
			return PendingStage{}, err
		}
	}
	return PendingStage{Recovery: journal.Recovery, Stage: stage}, nil
}

func directChild(parent, path string) bool {
	root, err := filepath.Abs(parent)
	if err != nil {
		return false
	}
	candidate, err := filepath.Abs(path)
	return err == nil && filepath.Dir(candidate) == root && path == filepath.Clean(path)
}
