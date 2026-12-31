package tdd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/seedplan"
	"github.com/reliant-labs/forge/pkg/svcerr"
)

// WriteTwice checks that a write is safe to repeat: it makes the same call
// twice and compares the rows of every table in db after each.
//
//	db := orders.NewMigratedTestDB(t)
//	svc := orders.NewTestOrders(t, orders.WithDB(db))
//	g := seedplan.SeedGraph(t, db, "orders")
//	tdd.WriteTwice(t, db, func() error {
//		_, err := svc.CloseOrder(ctx, connect.NewRequest(&pb.CloseOrderRequest{Id: g.PK("orders")}))
//		return err
//	})
//
// It fails the test when
//
//   - the first call returns an error or changes no row, because then the
//     input does not exercise the write and a pass would mean nothing;
//   - the second call ends in a server fault: an error a client reads as
//     Internal, Unknown, DataLoss, Unavailable, DeadlineExceeded or
//     Unimplemented (svcerr.Code). Any other code is accepted, since a
//     repeated delete may well answer NotFound;
//   - the second call adds, removes or changes a row. Columns named
//     updated_at are not compared; [IgnoreColumns] and [IgnoreTables] leave
//     out more.
//
// While the rpc is still forge's generated stub the test is skipped.
//
// It sees the database and nothing else: not an email sent twice, a second
// call to another system, a job queued elsewhere, two calls at the same
// moment, or a second response that differs from the first. Build the request
// inside call, so a handler that modifies it cannot affect the second call.
//
// db is the database the handler writes to: a project's orm.Context, or a
// *sql.DB through seedplan.StdDB.
func WriteTwice(t testing.TB, db seedplan.DB, call func() error, opts ...WriteTwiceOption) {
	t.Helper()
	cfg := writeTwiceConfig{columns: map[string]bool{"updated_at": true}, tables: map[string]bool{}}
	for _, opt := range opts {
		opt(&cfg)
	}

	before := snapshotRows(t, db, cfg)
	if err := call(); errors.Is(err, svcerr.ErrScaffoldStub) {
		t.Skipf("WriteTwice: the rpc is not implemented yet: %v", err)
	} else if err != nil {
		t.Fatalf("WriteTwice: the first call must succeed, got %s: %v\nGive it a valid request, and insert the rows it needs (seedplan.SeedGraph).", svcerr.Code(err), err)
	}
	first := snapshotRows(t, db, cfg)
	if len(diffRows(before, first)) == 0 {
		t.Fatalf("WriteTwice: the first call changed no row that is compared, so repeating it proves nothing.\nGive it a request that writes, and insert the rows it needs (seedplan.SeedGraph).")
	}

	err := call()
	if err != nil && serverFaults[svcerr.Code(err)] {
		t.Errorf("WriteTwice: the second, identical call ended in a server fault, %s: %v", svcerr.Code(err), err)
	}
	if diff := diffRows(first, snapshotRows(t, db, cfg)); len(diff) > 0 {
		t.Errorf("WriteTwice: the second, identical call changed the database:\n%s\n"+
			"A write that is safe to repeat leaves the rows as the first call left them. If a difference is harmless, leave it out with tdd.IgnoreColumns(\"table.column\") or tdd.IgnoreTables(\"table\").", formatDiff(diff))
	}
}

// WriteTwiceOption adjusts what [WriteTwice] compares.
type WriteTwiceOption func(*writeTwiceConfig)

type writeTwiceConfig struct {
	columns, tables map[string]bool
}

// IgnoreColumns leaves columns out of [WriteTwice]'s comparison: "last_seen_at"
// in every table, or "sessions.last_seen_at" in one. A table outside the
// public schema is written with its schema, "audit.events.at". A name no
// column has fails the test.
func IgnoreColumns(names ...string) WriteTwiceOption {
	return func(c *writeTwiceConfig) {
		for _, n := range names {
			c.columns[n] = true
		}
	}
}

// IgnoreTables leaves whole tables out of [WriteTwice]'s comparison, such as
// an audit log that records every call: "audit_log", or "audit.events" for a
// table outside the public schema. A name no table has fails the test.
func IgnoreTables(names ...string) WriteTwiceOption {
	return func(c *writeTwiceConfig) {
		for _, n := range names {
			c.tables[n] = true
		}
	}
}

// serverFaults are the codes that blame the server, not the request.
var serverFaults = map[connect.Code]bool{
	connect.CodeInternal: true, connect.CodeUnknown: true, connect.CodeDataLoss: true,
	connect.CodeUnavailable: true, connect.CodeDeadlineExceeded: true, connect.CodeUnimplemented: true,
}

// tableRows is one table's compared rows: column values as JSON, by row key.
type tableRows map[string]map[string]string

// tablesQuery lists every table with its columns and its primary key. A
// partitioned table is read through its parent only.
const tablesQuery = `
SELECT CASE WHEN n.nspname = 'public' THEN c.relname ELSE n.nspname || '.' || c.relname END,
       format('%I.%I', n.nspname, c.relname),
       COALESCE((SELECT json_agg(a.attname) FROM pg_attribute a
                 WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped), '[]')::text,
       COALESCE((SELECT json_agg(a.attname ORDER BY a.attnum) FROM pg_index i
                 JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum = ANY(i.indkey)
                 WHERE i.indrelid = c.oid AND i.indisprimary), '[]')::text
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p') AND NOT c.relispartition
  AND n.nspname <> 'information_schema' AND n.nspname NOT LIKE 'pg\_%'
ORDER BY 1`

type tableInfo struct {
	name, sql     string
	columns, pkey []string
}

// snapshotRows reads every compared row of db.
func snapshotRows(t testing.TB, db seedplan.DB, cfg writeTwiceConfig) map[string]tableRows {
	t.Helper()
	tables, err := listTables(db)
	if err != nil {
		t.Fatalf("WriteTwice: list the tables: %v", err)
	}
	unknown := maps.Clone(cfg.columns)
	delete(unknown, "updated_at") // the default, which no table has to have
	unknownTables := maps.Clone(cfg.tables)
	out := map[string]tableRows{}
	for _, tbl := range tables {
		delete(unknownTables, tbl.name)
		ignored := map[string]bool{}
		for _, col := range tbl.columns {
			delete(unknown, col)
			delete(unknown, tbl.name+"."+col)
			ignored[col] = cfg.columns[col] || cfg.columns[tbl.name+"."+col]
		}
		if cfg.tables[tbl.name] {
			continue
		}
		if out[tbl.name], err = readRows(db, tbl, ignored); err != nil {
			t.Fatalf("WriteTwice: read table %s: %v", tbl.name, err)
		}
	}
	if len(unknown)+len(unknownTables) > 0 {
		t.Fatalf("WriteTwice: told to ignore what this database does not have: columns %q, tables %q",
			slices.Sorted(maps.Keys(unknown)), slices.Sorted(maps.Keys(unknownTables)))
	}
	return out
}

func listTables(db seedplan.DB) ([]tableInfo, error) {
	rows, err := db.Query(context.Background(), tablesQuery)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []tableInfo
	for rows.Next() {
		var tbl tableInfo
		var columns, pkey string
		if err := rows.Scan(&tbl.name, &tbl.sql, &columns, &pkey); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal([]byte(columns), &tbl.columns), json.Unmarshal([]byte(pkey), &tbl.pkey)); err != nil {
			return nil, err
		}
		out = append(out, tbl)
	}
	return out, rows.Err()
}

func readRows(db seedplan.DB, tbl tableInfo, ignored map[string]bool) (tableRows, error) {
	rows, err := db.Query(context.Background(), "SELECT to_jsonb(t)::text FROM "+tbl.sql+" t")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := tableRows{}
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return nil, err
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal([]byte(text), &raw); err != nil {
			return nil, err
		}
		var key []string
		for _, col := range tbl.pkey {
			key = append(key, col+"="+string(raw[col]))
		}
		row := map[string]string{}
		for col, v := range raw {
			if !ignored[col] {
				row[col] = string(v)
			}
		}
		id := strings.Join(key, " ")
		if len(tbl.pkey) == 0 {
			// No key to follow a row by: it is its content, numbered so that
			// two equal rows stay two.
			content := formatRow(row)
			for n := 1; ; n++ {
				id = fmt.Sprintf("%s #%d", content, n)
				if _, taken := out[id]; !taken {
					break
				}
			}
		}
		out[id] = row
	}
	return out, rows.Err()
}

// diffRows describes what changed from a to b, one line per row, by table.
func diffRows(a, b map[string]tableRows) map[string][]string {
	out := map[string][]string{}
	for _, table := range slices.Sorted(maps.Keys(b)) {
		was, is := a[table], b[table]
		for _, id := range slices.Sorted(maps.Keys(is)) {
			old, existed := was[id]
			if !existed {
				out[table] = append(out[table], "added    "+clip(formatRow(is[id]), maxRowText))
				continue
			}
			var changes []string
			for _, col := range slices.Sorted(maps.Keys(is[id])) {
				if old[col] != is[id][col] {
					changes = append(changes, fmt.Sprintf("%s: %s -> %s", col, clip(old[col], maxValueText), clip(is[id][col], maxValueText)))
				}
			}
			if len(changes) > 0 {
				out[table] = append(out[table], clip("changed  "+clip(id, maxKeyText)+"  "+strings.Join(changes, ", "), maxRowText))
			}
		}
		for _, id := range slices.Sorted(maps.Keys(was)) {
			if _, still := is[id]; !still {
				out[table] = append(out[table], "removed  "+clip(formatRow(was[id]), maxRowText))
			}
		}
	}
	return out
}

// The failure message prints row contents into the test log, so its size is
// capped: per value, per key, per row and per table.
const (
	maxValueText = 80
	maxKeyText   = 200
	maxRowText   = 400
	maxTableRows = 5
)

func formatDiff(diff map[string][]string) string {
	var b strings.Builder
	for _, table := range slices.Sorted(maps.Keys(diff)) {
		lines := diff[table]
		fmt.Fprintf(&b, "  %s: %d row(s) differ\n", table, len(lines))
		for _, line := range lines[:min(len(lines), maxTableRows)] {
			fmt.Fprintf(&b, "    %s\n", line)
		}
		if more := len(lines) - maxTableRows; more > 0 {
			fmt.Fprintf(&b, "    ... and %d more\n", more)
		}
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func formatRow(row map[string]string) string {
	var cols []string
	for _, col := range slices.Sorted(maps.Keys(row)) {
		cols = append(cols, col+"="+row[col])
	}
	return strings.Join(cols, " ")
}

func clip(s string, limit int) string {
	if r := []rune(s); len(r) > limit {
		return string(r[:limit]) + "..."
	}
	return s
}
