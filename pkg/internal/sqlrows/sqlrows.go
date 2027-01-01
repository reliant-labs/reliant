// Package sqlrows reads a query's rows the way database/sql needs them read:
// closed on every path, and the error that ended the iteration (rows.Err)
// reported rather than mistaken for the end of the result.
//
// A loop over rows.Next that skips rows.Err cannot tell "no more rows" from
// "the connection dropped halfway": both end the loop, and the caller goes on
// with a truncated result as if it were whole. Each is that loop written once.
package sqlrows

import (
	"context"
	"database/sql"
)

// Querier runs a query: *sql.DB, *sql.Conn and *sql.Tx all satisfy it.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// Each runs query with args and hands each row to scan, stopping at scan's
// first error. The error that ended the iteration, if any, is returned too.
// The rows are closed before Each returns, so a caller on a single connection
// (*sql.Conn, *sql.Tx) may issue its next query at once.
func Each(ctx context.Context, q Querier, query string, args []any, scan func(*sql.Rows) error) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
