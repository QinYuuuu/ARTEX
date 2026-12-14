package db

import (
	"context"
	"encoding/json"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

// Borrow a caller's transaction without creating a nested transaction or
// savepoint. The outer owner remains responsible for commit and rollback.
func withAssetTx(core bun.IDB, fn func(context.Context, bun.IDB) error) error {
	ctx := context.Background()
	switch core.(type) {
	case bun.Tx, *bun.Tx:
		return fn(ctx, core)
	}
	return core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		return fn(ctx, tx)
	})
}

func assetText(value string) any {
	if value == "" {
		return nil
	}
	return value
}

// PostgreSQL infers the array type from the destination column. Encode each
// JSONB element separately, then let the dialect escape the array literal.
func assetJSONElements[T any](items []T) ([]string, error) {
	out := make([]string, len(items))
	for i, item := range items {
		data, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		out[i] = string(data)
	}
	return out, nil
}

// All asset types share task membership, attribution precedence and last_seen.
// The caller supplies the exact partial-index conflict target and type-specific
// merges. These expressions run on the conflicting row in PostgreSQL.
func (s *assetStoreImpl) assetUpsert(taskID int64, companyID *int64, values map[string]any, conflict string) *bun.InsertQuery {
	q := s.core.NewInsert().Table("assets")
	ids := []int64{}
	if taskID > 0 {
		ids = append(ids, taskID)
	}
	values["task_ids"] = pgdialect.Array(ids)
	values["company_id"] = companyID
	if _, ok := values["company_source"]; !ok {
		values["company_source"] = "scope"
	}
	for key, value := range values {
		switch v := value.(type) {
		case string:
			if err := postgresTextError(v); err != nil {
				return q.Err(err)
			}
		case []string:
			if err := postgresTextError(v...); err != nil {
				return q.Err(err)
			}
			if v == nil {
				v = []string{}
			}
			values[key] = pgdialect.Array(v)
		}
	}
	return q.Model(&values).On("CONFLICT " + conflict + " DO UPDATE").
		Set(`company_id = CASE
			WHEN EXCLUDED.company_source = 'explicit' THEN EXCLUDED.company_id
			WHEN assets.company_source = 'explicit' AND assets.company_id IS NOT NULL THEN assets.company_id
			ELSE COALESCE(EXCLUDED.company_id, assets.company_id)
		END`).
		Set(`company_source = CASE
			WHEN EXCLUDED.company_source = 'explicit' THEN 'explicit'
			WHEN assets.company_source = 'explicit' AND assets.company_id IS NOT NULL THEN 'explicit'
			WHEN EXCLUDED.company_id IS NOT NULL THEN 'scope'
			ELSE assets.company_source
		END`).
		Set("task_ids = ARRAY(SELECT DISTINCT unnest(assets.task_ids || EXCLUDED.task_ids))").
		Set("last_seen = now()").
		Returning("id")
}

// mergeAssetFields retains the existing value when the new field is NULL.
func mergeAssetFields(q *bun.InsertQuery, columns ...string) *bun.InsertQuery {
	for _, column := range columns {
		q.Set("?0 = COALESCE(EXCLUDED.?0, assets.?0)", bun.Ident(column))
	}
	return q
}

const mergeAssetPorts = `open_ports = ARRAY(
	SELECT DISTINCT ON ((elem->>'port')::int) elem
	FROM unnest(assets.open_ports || ?) AS elem
	ORDER BY (elem->>'port')::int,
		CASE WHEN elem->>'service' IS NOT NULL AND elem->>'service' <> '' THEN 0 ELSE 1 END
)`

const mergeAssetAuth = `auth = ARRAY(
	SELECT DISTINCT ON (elem::text) elem FROM unnest(assets.auth || EXCLUDED.auth) AS elem
)`
