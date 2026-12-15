package sqlite

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/uptrace/bun"
)

const minTrigram = 3

// Index writes use the exchange transaction. Maintenance uses the pinned connection.
type exchangeFTSStore interface {
	insert(int64, string) error
	delete(exchangeMatch) error
	optimize(context.Context) error
	merge(context.Context, int) error
}

type exchangeFTSStoreImpl struct{ db bun.IConn }

func newExchangeFTSStore(db bun.IConn) exchangeFTSStore {
	return &exchangeFTSStoreImpl{db: db}
}

// The trigram tokenizer requires at least three characters.
func ftsFilter(term string) (cond string, arg any, ok bool) {
	term = strings.TrimSpace(term)
	if utf8.RuneCountInString(term) < minTrigram {
		return "", nil, false
	}
	return `rowid IN (SELECT rowid FROM ex_fts WHERE ex_fts MATCH ?)`, ftsQuote(term), true
}

// ftsQuote wraps a term as an FTS5 string literal so that punctuation and query
// operators inside it (quotes, AND/OR/NEAR, *, ^) are matched literally instead
// of being parsed as query syntax.
func ftsQuote(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func (s *exchangeFTSStoreImpl) insert(rowID int64, content string) error {
	_, err := s.db.ExecContext(context.Background(), "INSERT INTO ex_fts(rowid,content) VALUES(?,?)", rowID, content)
	return err
}

func (s *exchangeFTSStoreImpl) delete(match exchangeMatch) error {
	_, err := s.db.ExecContext(context.Background(), `DELETE FROM ex_fts WHERE rowid IN (SELECT rowid FROM exchanges WHERE `+match.where+")", match.args...)
	return err
}

func (s *exchangeFTSStoreImpl) optimize(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO ex_fts(ex_fts) VALUES('optimize')`)
	return err
}

func (s *exchangeFTSStoreImpl) merge(ctx context.Context, pages int) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO ex_fts(ex_fts, rank) VALUES('merge', ?)`, -pages)
	return err
}
