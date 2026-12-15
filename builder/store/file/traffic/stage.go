package traffic

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type deleteStage struct {
	dir   string
	moves []stageMove
	done  bool
}

type stageJournal struct {
	Version int `json:"version"`
	Recovery
	Moves []stageMove `json:"moves"`
}

type stageMove struct {
	Source string `json:"source"`
	Staged string `json:"staged"`
}

const journalName = "journal.json"

func sanitize(s string) string {
	r := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "?", "_", "*", "_", "\"", "_", "<", "_", ">", "_", "|", "_")
	out := r.Replace(s)
	if out == "" || out == "_" {
		return "root"
	}
	if len(out) > 120 {
		out = out[:120]
	}
	return out
}

// AllHostTrees includes orphaned legacy directories. The caller takes this
// snapshot before opening the SQLite purge transaction.
func (s *store) AllHostTrees() ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), "_") {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

func (s *store) StageAll(trees []string) (DeleteStage, error) {
	return s.stage(trees, nil)
}

func (s *store) StageHosts(hosts []string, recovery *Recovery) (DeleteStage, error) {
	names := make([]string, 0, len(hosts))
	for _, host := range hosts {
		names = append(names, sanitize(host))
	}
	return s.stage(names, recovery)
}

func validTree(name string) bool {
	return filepath.IsLocal(name) && name != "." && filepath.Base(name) == name &&
		name != "_index" && name != "_ca" && name != "_blobs" && name != "_delete_staging"
}

// Rename on the same filesystem keeps deletion reversible and hides staged
// trees from legacy reference collection. A partial failure returns the stage
// so the caller can roll back SQLite and the file moves in the required order.
func (s *store) stage(names []string, recovery *Recovery) (DeleteStage, error) {
	journal := stageJournal{Version: 1}
	if recovery != nil {
		journal.Recovery = *recovery
	}
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		if !validTree(name) {
			return nil, fmt.Errorf("无效的历史流量目录 %q", name)
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		source := filepath.Join(s.dir, name)
		if _, err := os.Lstat(source); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("检查历史流量目录 %s: %w", source, err)
		}
		journal.Moves = append(journal.Moves, stageMove{Source: source})
	}
	// Exact deletion needs a journal even for SQLite-only hosts. PostgreSQL
	// can commit before SQLite, leaving the latter to be replayed on restart.
	if len(journal.Moves) == 0 && len(journal.Hosts) == 0 {
		return nil, nil
	}
	parent := filepath.Join(s.dir, "_delete_staging")
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, fmt.Errorf("创建流量暂存目录: %w", err)
	}
	dir, err := os.MkdirTemp(parent, "hosts-")
	if err != nil {
		return nil, fmt.Errorf("创建流量暂存目录: %w", err)
	}
	for i, m := range journal.Moves {
		journal.Moves[i].Staged = filepath.Join(dir, fmt.Sprintf("%d-%s", i, filepath.Base(m.Source)))
	}
	if err := writeJournal(filepath.Join(dir, journalName), journal); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	stage := &deleteStage{dir: dir}
	for _, move := range journal.Moves {
		if err := os.Rename(move.Source, move.Staged); err != nil {
			return stage, fmt.Errorf("移出历史流量目录 %s: %w", move.Source, err)
		}
		stage.moves = append(stage.moves, move)
	}
	return stage, nil
}

func writeJournal(path string, journal stageJournal) error {
	raw, err := json.Marshal(journal)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(raw); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func (s *deleteStage) Commit() error {
	if s.done {
		return nil
	}
	if err := os.RemoveAll(s.dir); err != nil {
		return fmt.Errorf("remove traffic stage: %w", err)
	}
	s.done = true
	return nil
}

// Rollback restores moves in reverse order. Keep the journal on conflicts
// so that startup can retry any moves that are still pending.
func (s *deleteStage) Rollback() error {
	if s.done {
		return nil
	}
	var errs []error
	for i := len(s.moves) - 1; i >= 0; i-- {
		move := s.moves[i]
		if _, err := os.Lstat(move.Source); err == nil {
			errs = append(errs, fmt.Errorf("restore destination already exists: %s", move.Source))
			continue
		} else if !os.IsNotExist(err) {
			errs = append(errs, fmt.Errorf("inspect restore destination %s: %w", move.Source, err))
			continue
		}
		if err := os.Rename(move.Staged, move.Source); err != nil {
			errs = append(errs, fmt.Errorf("restore %s: %w", move.Source, err))
			continue
		}
		s.moves = append(s.moves[:i], s.moves[i+1:]...)
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return s.Commit()
}
