package sqlite

import (
	"context"

	"github.com/uptrace/bun"
)

type BlobRefStore interface {
	Hashes() (map[string]struct{}, error)
}

type blobRefStore struct{ db bun.IConn }

func NewBlobRefStore(db *DB) BlobRefStore {
	return &blobRefStore{db: db.BunDB.DB}
}

func (s *blobRefStore) Hashes() (map[string]struct{}, error) {
	rows, err := s.db.QueryContext(context.Background(), "SELECT DISTINCT hash FROM blob_refs")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	refs := make(map[string]struct{})
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return nil, err
		}
		refs[hash] = struct{}{}
	}
	return refs, rows.Err()
}

func (s *blobRefStore) link(hash, id string) error {
	if hash == "" {
		return nil
	}
	_, err := s.db.ExecContext(context.Background(), "INSERT OR IGNORE INTO blob_refs(hash,exchange_id) VALUES(?,?)", hash, id)
	return err
}

func (s *blobRefStore) delete(match exchangeMatch) error {
	_, err := s.db.ExecContext(context.Background(), `DELETE FROM blob_refs WHERE exchange_id IN (SELECT id FROM exchanges WHERE `+match.where+")", match.args...)
	return err
}
