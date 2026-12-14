package db

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/uptrace/bun"
)

var ErrChatMentionUnavailable = errors.New("管理后台数据源(PostgreSQL)未连接")

type ChatMentionStore interface {
	Finding(int64) (*DBFinding, error)
	Assets([]int64) ([]*Asset, error)
	Company(int64) (*Company, error)
	Scope(int64) ([]ScopeRule, error)
	Search(context.Context, string, string, string) (ChatMentionPage, error)
}

type chatMentionStore struct {
	db *DB
}

// NewChatMentionStore borrows the initialized shared connection.
func NewChatMentionStore() ChatMentionStore { return NewChatMentionStoreWithDB(GetDB()) }

// NewChatMentionStoreWithDB returns a store that reports ErrChatMentionUnavailable for a nil connection.
func NewChatMentionStoreWithDB(d *DB) ChatMentionStore { return &chatMentionStore{db: d} }

func (s *chatMentionStore) Finding(id int64) (*DBFinding, error) {
	if s.db == nil {
		return nil, ErrChatMentionUnavailable
	}
	return NewFindingStoreWithDB(s.db).GetFinding(id)
}

func (s *chatMentionStore) Assets(ids []int64) ([]*Asset, error) {
	if s.db == nil {
		return nil, ErrChatMentionUnavailable
	}
	return NewAssetStoreWithDB(s.db).GetByIDs(ids)
}

func (s *chatMentionStore) Company(id int64) (*Company, error) {
	if s.db == nil {
		return nil, ErrChatMentionUnavailable
	}
	return NewCompanyStoreWithDB(s.db).GetCompany(id)
}

func (s *chatMentionStore) Scope(id int64) ([]ScopeRule, error) {
	if s.db == nil {
		return nil, ErrChatMentionUnavailable
	}
	return NewCompanyStoreWithDB(s.db).GetScope(id)
}

// ChatMention is a lightweight search result. Details are read again on send.
type ChatMention struct {
	Kind        string `json:"kind"`
	ID          int64  `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

type ChatMentionPage struct {
	Items      []ChatMention `json:"items"`
	NextCursor string        `json:"next_cursor,omitempty"`
}

var ErrInvalidChatMentionCursor = errors.New("分页位置无效，请重新搜索")

type chatMentionCursor struct {
	ID    int64  `json:"id"`
	Kind  string `json:"kind"`
	Exact bool   `json:"exact"`
	Scope string `json:"scope"`
	Query string `json:"query"`
}

func ValidChatMentionKind(kind string) bool {
	switch kind {
	case "finding", "company", "asset", "endpoint", "ip", "app", "root_domain", "subdomain", "service":
		return true
	}
	return false
}

const chatMentionPageSize = 20

func (s *chatMentionStore) Search(ctx context.Context, kind, query, cursor string) (ChatMentionPage, error) {
	if s.db == nil {
		return ChatMentionPage{}, ErrChatMentionUnavailable
	}
	page := ChatMentionPage{Items: make([]ChatMention, 0)}
	if kind != "" && !ValidChatMentionKind(kind) {
		return page, fmt.Errorf("不支持的引用类型")
	}
	var after chatMentionCursor
	if cursor != "" {
		if len(cursor) > 2048 {
			return page, ErrInvalidChatMentionCursor
		}
		blob, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || json.Unmarshal(blob, &after) != nil || after.ID <= 0 ||
			!ValidChatMentionKind(after.Kind) || after.Scope != kind || after.Query != query {
			return page, ErrInvalidChatMentionCursor
		}
	}
	if err := postgresTextError(query); err != nil {
		return page, err
	}

	matches := s.chatMentionMatches(kind, query, after)
	q := s.db.Core.NewSelect().TableExpr("(?) AS matches", matches).
		Column("kind", "id").ColumnExpr("left(label, 160) AS label, left(description, 240) AS description")
	if err := limitChatMentions(q).Scan(ctx, &page.Items); err != nil {
		return page, err
	}
	if len(page.Items) > chatMentionPageSize {
		page.Items = page.Items[:chatMentionPageSize]
		last := page.Items[len(page.Items)-1]
		blob, _ := json.Marshal(chatMentionCursor{last.ID, last.Kind, fmt.Sprint(last.ID) == query, kind, query})
		page.NextCursor = base64.RawURLEncoding.EncodeToString(blob)
	}
	return page, nil
}

// Each source and the merged page use the same order and one lookahead row.
func limitChatMentions(q *bun.SelectQuery) *bun.SelectQuery {
	return q.Order("exact DESC", "id DESC", "kind").Limit(chatMentionPageSize + 1)
}

func (s *chatMentionStore) chatMentionMatches(kind, query string, after chatMentionCursor) *bun.SelectQuery {
	core := s.db.Core
	pattern := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(query) + "%"
	var matches *bun.SelectQuery
	add := func(source *bun.SelectQuery) {
		source.ColumnExpr("id::text = ? AS exact", query)
		q := core.NewSelect().TableExpr("(?) AS candidates", source)
		if after.ID > 0 {
			// Only kind sorts ascending. IDs may coincide across tables.
			q.Where("(exact, id) < (?, ?) OR (exact = ? AND id = ? AND kind > ?)",
				after.Exact, after.ID, after.Exact, after.ID, after.Kind)
		}
		if matches == nil {
			matches = limitChatMentions(q)
		} else {
			matches.UnionAll(limitChatMentions(q))
		}
	}

	if kind == "" || kind == "finding" {
		q := core.NewSelect().Table("findings").
			ColumnExpr("'finding' AS kind, id, COALESCE(NULLIF(name,''), vulnclass) AS label").
			ColumnExpr("concat_ws(' · ', severity, status, left(summary, 160)) AS description")
		if query != "" {
			q.Where("id::text = ? OR concat_ws(' ', name, vulnclass, summary) ILIKE ?", query, pattern)
		}
		add(q)
	}
	if kind == "" || kind == "company" {
		q := core.NewSelect().Table("companies").
			ColumnExpr("'company' AS kind, id, name AS label, nkey AS description")
		if query != "" {
			q.Where("id::text = ? OR name ILIKE ? OR nkey ILIKE ?", query, pattern, pattern)
		}
		add(q)
	}
	if kind != "finding" && kind != "company" {
		q := core.NewSelect().Table("assets").ColumnExpr("type AS kind, id").
			ColumnExpr(`CASE WHEN type='endpoint' THEN concat_ws(' ',NULLIF(method,''),url)
				ELSE COALESCE(NULLIF(app_name,''),NULLIF(url,''),NULLIF(domain,''),NULLIF(ip,''),NULLIF(bundle_id,''),'资产 #'||id::text)
				END AS label`).
			ColumnExpr(`concat_ws(' · ',type,NULLIF(page_title,''),NULLIF(service_name,''),NULLIF(bundle_id,''),NULLIF(ip,''),port::text) AS description`)
		if kind != "" && kind != "asset" {
			q.Where("type = ?", kind)
		}
		if query != "" {
			q.Where("id::text = ? OR concat_ws(' ',domain,root_domain,ip,url,app_name,bundle_id,page_title,service_name,method) ILIKE ?", query, pattern)
		}
		add(q)
	}
	return matches
}
