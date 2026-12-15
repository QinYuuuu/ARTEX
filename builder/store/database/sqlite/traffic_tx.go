package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Bind the original SQLite statements through the Bun pool's driver. In
// particular, binary payloads and text containing NUL must remain bound values.
func (s *exchangeStore) Record(item Exchange, content string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = s.write(tx, item, content, false); err != nil {
		return err
	}
	return tx.Commit()
}

// Import commits the archive in one transaction. Existing IDs win on retries.
func (s *exchangeStore) Import(items []Exchange) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var imported int64
	for _, item := range items {
		added, err := s.write(tx, item, "", true)
		if err != nil {
			return imported, err
		}
		if added {
			imported++
		}
	}
	return imported, tx.Commit()
}

func (s *exchangeStore) write(tx *sql.Tx, item Exchange, content string, restore bool) (bool, error) {
	rowID, added, err := s.insert(tx, item)
	if err != nil || (!added && restore) {
		return false, err
	}
	if !added {
		// A replacement needs the old rowid to remove its FTS entry and
		// must release any blob references that the new row no longer uses.
		if _, err := s.deleteMatching(tx, exchangeMatch{"id=?", []any{item.ID}}); err != nil {
			return false, err
		}
		rowID, added, err = s.insert(tx, item)
		if err != nil {
			return false, err
		}
		if !added {
			return false, fmt.Errorf("replace exchange %q: row not inserted", item.ID)
		}
	}
	bodies := exchangeBodyStore{db: tx}
	refs := blobRefStore{db: tx}
	if err := bodies.insert(item, restore); err != nil {
		return false, err
	}
	for _, hash := range []string{item.ReqBlob, item.RespBlob} {
		if err := refs.link(hash, item.ID); err != nil {
			return false, err
		}
	}
	if restore {
		content = strings.Join([]string{item.URL, item.ReqHead, string(item.ReqBody), item.RespHead, string(item.RespBody)}, "\n")
	}
	if err := newExchangeFTSStore(tx).insert(rowID, content); err != nil {
		return false, err
	}
	return true, nil
}

// DeleteStage holds the four-table deletion open while files and the task
// database are staged. The caller must commit or roll back each successful stage.
type DeleteStage interface {
	Deleted() int64
	Commit() error
	Rollback() error
}

type deleteStage struct {
	tx      *sql.Tx
	deleted int64
}

func (stage *deleteStage) Deleted() int64 { return stage.deleted }
func (stage *deleteStage) Commit() error  { return stage.tx.Commit() }
func (stage *deleteStage) Rollback() error {
	err := stage.tx.Rollback()
	if errors.Is(err, sql.ErrTxDone) {
		return nil
	}
	return err
}

type exchangeMatch struct {
	where string
	args  []any
}

func (s *exchangeStore) StageDeleteHost(host string) (DeleteStage, error) {
	return s.stage([]exchangeMatch{{"host LIKE ?", []any{"%" + host + "%"}}})
}

func (s *exchangeStore) StageDeleteAll() (DeleteStage, error) {
	return s.stage([]exchangeMatch{{where: "1=1"}})
}

func (s *exchangeStore) StageDeleteExact(hosts []string) (DeleteStage, error) {
	matches := make([]exchangeMatch, len(hosts))
	for i, h := range hosts {
		matches[i] = exchangeMatch{"host=?", []any{h}}
	}
	return s.stage(matches)
}

func (s *exchangeStore) stage(matches []exchangeMatch) (DeleteStage, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	stage := &deleteStage{tx: tx}
	for _, match := range matches {
		n, err := s.deleteMatching(tx, match)
		if err != nil {
			return nil, errors.Join(err, stage.Rollback())
		}
		stage.deleted += n
	}
	return stage, nil
}

// Every dependent delete selects IDs from exchanges, so metadata goes last.
func (s *exchangeStore) deleteMatching(tx *sql.Tx, match exchangeMatch) (int64, error) {
	if err := newExchangeFTSStore(tx).delete(match); err != nil {
		return 0, fmt.Errorf("删除全文索引: %w", err)
	}
	bodies := exchangeBodyStore{db: tx}
	refs := blobRefStore{db: tx}
	if err := bodies.delete(match); err != nil {
		return 0, fmt.Errorf("删除正文: %w", err)
	}
	if err := refs.delete(match); err != nil {
		return 0, fmt.Errorf("删除 blob 引用: %w", err)
	}
	n, err := s.delete(tx, match)
	if err != nil {
		return 0, fmt.Errorf("删除索引行: %w", err)
	}
	return n, nil
}
