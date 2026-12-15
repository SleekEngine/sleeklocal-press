package state

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// QuerySiteSQLiteReadOnly opens a WordPress site's .ht.sqlite database in strict read-only mode
// (mode=ro, query_only=ON, 5s timeout) and returns at most limit rows (max 200).
// Lives inside internal/state so modernc.org/sqlite stays strictly isolated in slpressd.
func QuerySiteSQLiteReadOnly(ctx context.Context, sqliteFile string, sqlText string, limit int) ([]string, []map[string]any, bool, error) {
	if _, err := os.Stat(sqliteFile); err != nil {
		return nil, nil, false, fmt.Errorf("SQLite site database not found at %s: %w", sqliteFile, err)
	}
	if limit <= 0 || limit > 200 {
		limit = 200
	}

	dsn := fmt.Sprintf("file:%s?mode=ro&_pragma=query_only(ON)&_pragma=busy_timeout(5000)", filepath.ToSlash(sqliteFile))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, nil, false, fmt.Errorf("open SQLite read-only: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	rows, err := db.QueryContext(qCtx, sqlText)
	if err != nil {
		return nil, nil, false, err
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return nil, nil, false, err
	}

	out := make([]map[string]any, 0, 32)
	truncated := false
	for rows.Next() {
		if len(out) >= limit {
			truncated = true
			break
		}
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, nil, false, err
		}
		rec := make(map[string]any, len(cols))
		for i, c := range cols {
			switch v := vals[i].(type) {
			case []byte:
				rec[c] = string(v)
			default:
				rec[c] = v
			}
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, false, err
	}
	return cols, out, truncated, nil
}
