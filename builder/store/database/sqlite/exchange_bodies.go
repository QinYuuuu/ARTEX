package sqlite

import (
	"context"
	"database/sql"
	"strings"

	"github.com/uptrace/bun"
)

// ErrNoBody preserves the missing-record error for legacy evidence reads.
var ErrNoBody = sql.ErrNoRows

type ExchangeBodyStore interface {
	Get(context.Context, string) (StoredExchange, error)
	ForHosts([]string, func(StoredExchange) error) error
}

type exchangeBodyStore struct{ db bun.IConn }

func NewExchangeBodyStore(db *DB) ExchangeBodyStore {
	return &exchangeBodyStore{db: db.BunDB.DB}
}

// StoredExchange distinguishes missing legacy files from empty inline bodies.
type StoredExchange struct {
	Exchange
	Path    string
	HasBody bool
}

// Old file-backed rows can have NULL metadata. They still carry a usable path.
const selectBodies = `SELECT e.id,COALESCE(e.ts,0),COALESCE(e.host,''),COALESCE(e.method,''),
	COALESCE(e.url_template,''),COALESCE(e.url,''),COALESCE(e.status,0),COALESCE(e.content_type,''),
	COALESCE(e.req_len,0),COALESCE(e.resp_len,0),COALESCE(e.path,''),
	b.id IS NOT NULL,COALESCE(b.req_head,''),b.req_body,COALESCE(b.req_blob,''),
	COALESCE(b.resp_head,''),b.resp_body,COALESCE(b.resp_blob,'')
	FROM exchanges e LEFT JOIN exchange_bodies b ON b.id=e.id`

func scanBody(row interface{ Scan(...any) error }) (StoredExchange, error) {
	var v StoredExchange
	err := row.Scan(&v.ID, &v.TS, &v.Host, &v.Method, &v.URLTemplate, &v.URL, &v.Status, &v.ContentType,
		&v.ReqLen, &v.RespLen, &v.Path, &v.HasBody, &v.ReqHead, &v.ReqBody, &v.ReqBlob,
		&v.RespHead, &v.RespBody, &v.RespBlob)
	return v, err
}

func (s *exchangeBodyStore) Get(ctx context.Context, id string) (StoredExchange, error) {
	return scanBody(s.db.QueryRowContext(ctx, selectBodies+" WHERE e.id=?", id))
}

// ForHosts reads each row pair from the same cursor, including legacy rows.
func (s *exchangeBodyStore) ForHosts(hosts []string, visit func(StoredExchange) error) error {
	if len(hosts) == 0 {
		return nil
	}
	args := make([]any, len(hosts))
	for i, host := range hosts {
		args[i] = host
	}
	marks := strings.Repeat(",?", len(hosts))[1:]
	rows, err := s.db.QueryContext(context.Background(), selectBodies+" WHERE e.host IN ("+marks+") ORDER BY e.ts,e.id", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		item, err := scanBody(rows)
		if err != nil {
			return err
		}
		if !item.HasBody && strings.TrimSpace(item.Path) == "" {
			return sql.ErrNoRows
		}
		if err := visit(item); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (s *exchangeBodyStore) insert(item Exchange, restore bool) error {
	verb := "INSERT OR REPLACE"
	if restore {
		verb = "INSERT"
	}
	_, err := s.db.ExecContext(context.Background(), verb+` INTO exchange_bodies(id,req_head,req_body,req_blob,resp_head,resp_body,resp_blob)
VALUES(?,?,?,?,?,?,?)`, item.ID, item.ReqHead, item.ReqBody, nullIfEmpty(item.ReqBlob),
		item.RespHead, item.RespBody, nullIfEmpty(item.RespBlob))
	return err
}

func (s *exchangeBodyStore) delete(match exchangeMatch) error {
	_, err := s.db.ExecContext(context.Background(), `DELETE FROM exchange_bodies WHERE id IN (SELECT id FROM exchanges WHERE `+match.where+")", match.args...)
	return err
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
