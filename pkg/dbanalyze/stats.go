package dbanalyze

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// StatsSchemaVersion names StatsSnapshot's JSON shape. A consumer that stores
// snapshots (a sampler keeping them to diff later) checks it before reading;
// fields are only ever added under it.
const StatsSchemaVersion = "forge.db-stats/v1"

// StatsSnapshot is one database's catalog and statistics counters at a moment,
// as a plain value: what [Advise] judges. It is read from a live connection
// ([Source.StatsSnapshot], [Session.StatsSnapshot], or [ReadStatsSnapshot] on
// a connection the caller opened), or decoded from JSON a
// sampler stored earlier, so the same rules run before a merge on a clone and
// after a deploy on what production reported.
//
// The counters (seq_scan, idx_scan, …) are cumulative since StatsReset, and
// per server: a replica counts its own reads. A rule that reads them
// compares two snapshots of the same server over a window.
//
// Relations in pg_catalog, information_schema, pg_toast and pg_temp_* are
// left out, as are relations an extension owns.
type StatsSnapshot struct {
	// Schema is StatsSchemaVersion.
	Schema string `json:"schema"`
	// Database is the database the snapshot was read from (current_database).
	Database         string `json:"database"`
	ServerVersionNum int    `json:"server_version_num"`
	// TakenAt is the server's clock when the snapshot was read.
	TakenAt time.Time `json:"taken_at"`
	// StatsReset is when the database's statistics counters were last reset
	// (pg_stat_database.stats_reset); nil when they never were.
	StatsReset *time.Time `json:"stats_reset,omitempty"`
	// Tables, Indexes and ForeignKeys are sorted by schema, table, name.
	Tables      []TableStats `json:"tables"`
	Indexes     []IndexStats `json:"indexes"`
	ForeignKeys []ForeignKey `json:"foreign_keys"`
	// Extensions are the extensions installed in the database, by name:
	// what tells a reader whether pg_stat_statements or hypopg is there.
	Extensions []Extension `json:"extensions,omitempty"`
	// Statements are pg_stat_statements' counters for this database, one
	// per statement (queryid, summed over roles), the SnapshotStatements
	// with the most execution time first. Nil when pg_stat_statements is
	// not installed in the database or not loaded; StatementsNote then says
	// which.
	Statements []StatementStats `json:"statements,omitempty"`
	// StatementsReset is when pg_stat_statements' counters were last reset
	// (pg_stat_statements_info, extension version 1.9 and newer); nil when
	// unknown.
	StatementsReset *time.Time `json:"statements_reset,omitempty"`
	// StatementsNote says why Statements is empty, or that some statements'
	// text is hidden from the reading role: "" when there is nothing to say.
	StatementsNote string `json:"statements_note,omitempty"`
}

// Extension is one installed extension.
type Extension struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	// Schema holds the extension's objects.
	Schema string `json:"schema"`
}

// StatementStats is one statement's pg_stat_statements counters in a
// database, summed over the roles that ran it. Like every counter in a
// snapshot they are cumulative, since StatementsReset or since postgres
// first saw the statement.
type StatementStats struct {
	// QueryID is pg_stat_statements' queryid: stable while the relations
	// the statement reads keep their OIDs, so not across a restore or a
	// clone.
	QueryID int64 `json:"queryid"`
	// Query is the statement as pg_stat_statements keeps it, its constants
	// replaced by $n; HiddenQueryText when the reading role may not see it
	// (grant it pg_read_all_stats, or pg_monitor).
	Query string `json:"query"`
	Calls int64  `json:"calls"`
	// TotalExecMS is the time spent executing it, in milliseconds.
	TotalExecMS    float64 `json:"total_exec_ms"`
	Rows           int64   `json:"rows"`
	SharedBlksHit  int64   `json:"shared_blks_hit"`
	SharedBlksRead int64   `json:"shared_blks_read"`
}

// HiddenQueryText is the text pg_stat_statements shows a role for a
// statement another role ran, unless it holds pg_read_all_stats.
const HiddenQueryText = "<insufficient privilege>"

// SnapshotStatements is how many of pg_stat_statements' statements a
// snapshot keeps: those with the most total execution time.
const SnapshotStatements = 200

// snapshotMarker opens every statement a snapshot runs, so the slow-query
// rule knows its own reads in pg_stat_statements and leaves them out.
const snapshotMarker = "/* forge dbanalyze snapshot */"

// TableStats is one table (or partitioned table, or materialized view) with
// its pg_stat_all_tables counters. A partitioned table has no counters of its
// own: its partitions, listed as tables too, carry them.
type TableStats struct {
	Schema string `json:"schema"`
	Name   string `json:"name"`
	// Kind is TableKindTable, TableKindPartitioned or
	// TableKindMaterializedView.
	Kind string `json:"kind"`
	// EstimatedRows is pg_class.reltuples, nil while postgres has none (the
	// table was never analyzed or vacuumed).
	EstimatedRows *int64 `json:"estimated_rows,omitempty"`
	// SizeBytes is pg_class.relpages × block_size: the heap's size as of the
	// last VACUUM or ANALYZE, read without taking a lock on the table.
	SizeBytes int64 `json:"size_bytes"`

	SeqScan         int64      `json:"seq_scan"`
	SeqTupRead      int64      `json:"seq_tup_read"`
	IdxScan         int64      `json:"idx_scan"`
	IdxTupFetch     int64      `json:"idx_tup_fetch"`
	TupInserted     int64      `json:"n_tup_ins"`
	TupUpdated      int64      `json:"n_tup_upd"`
	TupDeleted      int64      `json:"n_tup_del"`
	LiveTuples      int64      `json:"n_live_tup"`
	DeadTuples      int64      `json:"n_dead_tup"`
	LastVacuum      *time.Time `json:"last_vacuum,omitempty"`
	LastAutovacuum  *time.Time `json:"last_autovacuum,omitempty"`
	LastAnalyze     *time.Time `json:"last_analyze,omitempty"`
	LastAutoanalyze *time.Time `json:"last_autoanalyze,omitempty"`
}

// TableStats.Kind values.
const (
	TableKindTable            = "table"
	TableKindPartitioned      = "partitioned"
	TableKindMaterializedView = "materialized_view"
)

// IndexStats is one index with its pg_stat_all_indexes counters. An index
// that is a partition of a partitioned index is left out: its parent stands
// for it.
type IndexStats struct {
	// OID identifies the index within this database, including across renames.
	OID    uint32 `json:"oid,omitempty"`
	Schema string `json:"schema"`
	// Table is the indexed table's name, in Schema.
	Table string `json:"table"`
	Name  string `json:"name"`
	// Method is the access method: btree, hash, gin, gist, brin, ….
	Method string `json:"method"`
	// Keys are the key columns, in order; Include the INCLUDE columns.
	Keys    []IndexKey `json:"keys"`
	Include []string   `json:"include"`
	// Predicate is a partial index's WHERE clause, "" for a full index.
	Predicate string `json:"predicate,omitempty"`
	Unique    bool   `json:"unique"`
	Primary   bool   `json:"primary"`
	// NullsNotDistinct means uniqueness also forbids duplicate NULL keys (postgres 15+).
	NullsNotDistinct bool `json:"nulls_not_distinct,omitempty"`
	// Valid is pg_index.indisvalid: false for an index a failed CREATE
	// INDEX CONCURRENTLY left behind, or one still being built (Building).
	Valid bool `json:"valid"`
	// Building reports a CREATE INDEX CONCURRENTLY or REINDEX CONCURRENTLY
	// in progress on it (pg_stat_progress_create_index).
	Building bool `json:"building,omitempty"`
	// Partitioned marks an index on a partitioned table.
	Partitioned bool `json:"partitioned,omitempty"`
	// Constraint names the primary key, unique or exclusion constraint the
	// index implements, "" when it implements none.
	Constraint string `json:"constraint,omitempty"`
	// Definition is pg_get_indexdef: the CREATE INDEX statement.
	Definition string `json:"definition"`
	// SizeBytes is pg_class.relpages × block_size, read without a lock.
	SizeBytes int64 `json:"size_bytes"`

	IdxScan     int64 `json:"idx_scan"`
	IdxTupRead  int64 `json:"idx_tup_read"`
	IdxTupFetch int64 `json:"idx_tup_fetch"`
	// LastIdxScan is the last scan's time (postgres 16 and newer).
	LastIdxScan *time.Time `json:"last_idx_scan,omitempty"`
}

// IndexKey is one key column of an index: a table column or an expression,
// with how it is ordered and compared.
type IndexKey struct {
	// Column is the table column, "" for an expression key.
	Column string `json:"column,omitempty"`
	// Expression is an expression key as postgres prints it ("lower(email)").
	Expression string `json:"expression,omitempty"`
	OpClass    string `json:"opclass"`
	// Collation is "" for a type that has none.
	Collation  string `json:"collation,omitempty"`
	Descending bool   `json:"descending,omitempty"`
	NullsFirst bool   `json:"nulls_first,omitempty"`
}

// ForeignKey is one foreign-key constraint. A partition's copy of its
// parent's constraint is left out: the parent's stands for it.
type ForeignKey struct {
	Schema string `json:"schema"`
	// Table is the referencing table, in Schema.
	Table   string   `json:"table"`
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
	// RefSchema.RefTable (RefColumns) is the referenced key.
	RefSchema  string   `json:"ref_schema"`
	RefTable   string   `json:"ref_table"`
	RefColumns []string `json:"ref_columns"`
	// OnDelete is the referential action: "no action", "restrict",
	// "cascade", "set null" or "set default".
	OnDelete string `json:"on_delete"`
	// Valid is false for a constraint added NOT VALID and not yet validated.
	Valid bool `json:"valid"`
}

// StatsSnapshot reads the target's catalog and statistics counters. The
// source's connection is read-only, so this is the read to take of a
// database nothing may write to: production, through a role granted
// pg_monitor (pg_read_all_stats) so every counter is visible.
func (s *Source) StatsSnapshot(ctx context.Context) (*StatsSnapshot, error) {
	return ReadStatsSnapshot(ctx, s.conn)
}

// PgxQuerier is a pgx connection a snapshot is read over: a *pgx.Conn, a
// pgx.Tx, a *pgxpool.Conn or a *pgxpool.Pool.
type PgxQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// ReadStatsSnapshot reads the catalog and statistics counters over a
// connection the caller already opened — dialled with its own TLS config
// (a pod IP verified against the Service name the certificate names, an
// in-memory CA) that a connection string cannot spell. It is what
// [Source.StatsSnapshot] reads.
//
// It only reads (catalog and pg_stat_* SELECTs) and changes no session
// setting; the caller owns the connection, so making it read-only
// (default_transaction_read_only in the config's RuntimeParams, or a
// BEGIN READ ONLY transaction passed as conn) and bounding it
// (statement_timeout, lock_timeout) are the caller's. Through a role granted
// pg_monitor (pg_read_all_stats) every counter and statement text is
// visible; without it, StatementsNote says what is hidden.
func ReadStatsSnapshot(ctx context.Context, conn PgxQuerier) (*StatsSnapshot, error) {
	return readStatsSnapshot(ctx, pgxQuerier{conn})
}

// StatsSnapshot reads the session database's catalog and statistics
// counters: on a clone or scratch database, the schema the migrations left.
// A clone has its target's row estimates but none of its counters, which
// postgres keeps per database.
func (s *Session) StatsSnapshot(ctx context.Context) (*StatsSnapshot, error) {
	return readStatsSnapshot(ctx, sqlQuerier{s.q()})
}

func readStatsSnapshot(ctx context.Context, q rowQuerier) (*StatsSnapshot, error) {
	var doc string
	if err := q.QueryRowContext(ctx, statsSnapshotSQL).Scan(&doc); err != nil {
		return nil, fmt.Errorf("read the catalog and statistics: %w", err)
	}
	snap := &StatsSnapshot{}
	if err := json.Unmarshal([]byte(doc), snap); err != nil {
		return nil, fmt.Errorf("decode the catalog and statistics: %w", err)
	}
	snap.Schema = StatsSchemaVersion
	if err := readStatements(ctx, q, snap); err != nil {
		return nil, err
	}
	return snap, nil
}

// readStatements fills the snapshot's Statements from pg_stat_statements
// when the database has the extension and the server loaded it, and says in
// StatementsNote why not otherwise. Whether it is loaded is read before the
// view is: reading it unloaded fails, which would abort a transaction the
// snapshot is read in.
func readStatements(ctx context.Context, q rowQuerier, snap *StatsSnapshot) error {
	i := slices.IndexFunc(snap.Extensions, func(e Extension) bool { return e.Name == "pg_stat_statements" })
	if i < 0 {
		snap.StatementsNote = "pg_stat_statements is not installed in this database: add it to shared_preload_libraries " +
			"and CREATE EXTENSION pg_stat_statements"
		return nil
	}
	ext := snap.Extensions[i]
	var preload string
	if err := q.QueryRowContext(ctx, snapshotMarker+" SELECT current_setting('shared_preload_libraries')").Scan(&preload); err != nil {
		return fmt.Errorf("read shared_preload_libraries: %w", err)
	}
	if !preloads(preload, "pg_stat_statements") {
		snap.StatementsNote = "pg_stat_statements is installed but not loaded: add it to shared_preload_libraries " +
			"(a restart) to record statements"
		return nil
	}
	view := quoteIdent(ext.Schema) + ".pg_stat_statements"
	reset := "NULL::timestamptz"
	if extensionAtLeast(ext.Version, 1, 9) {
		reset = "(SELECT stats_reset FROM " + quoteIdent(ext.Schema) + ".pg_stat_statements_info)"
	}
	var doc string
	if err := q.QueryRowContext(ctx, fmt.Sprintf(statementsSQL, view, SnapshotStatements, reset)).Scan(&doc); err != nil {
		return fmt.Errorf("read pg_stat_statements: %w", err)
	}
	var st struct {
		Statements []StatementStats `json:"statements"`
		Reset      *time.Time       `json:"stats_reset"`
	}
	if err := json.Unmarshal([]byte(doc), &st); err != nil {
		return fmt.Errorf("decode pg_stat_statements: %w", err)
	}
	snap.Statements, snap.StatementsReset = st.Statements, st.Reset
	if snap.Statements == nil {
		snap.Statements = []StatementStats{}
	}
	hidden := 0
	for _, s := range snap.Statements {
		if s.Query == HiddenQueryText {
			hidden++
		}
	}
	if hidden > 0 {
		snap.StatementsNote = fmt.Sprintf("%d of %d statements' text is hidden from this role: grant it pg_monitor "+
			"(pg_read_all_stats) to read it", hidden, len(snap.Statements))
	}
	return nil
}

// preloads reports whether a shared_preload_libraries value names lib: a
// comma-separated list of names or paths, each possibly quoted.
func preloads(setting, lib string) bool {
	for _, p := range strings.Split(setting, ",") {
		p = strings.Trim(strings.TrimSpace(p), `"`)
		p = strings.TrimSuffix(path.Base(p), ".so")
		if p == lib {
			return true
		}
	}
	return false
}

// extensionAtLeast reports whether an extension version "major.minor" is at
// least major.minor.
func extensionAtLeast(version string, major, minor int) bool {
	ma, mi, _ := strings.Cut(version, ".")
	x, err := strconv.Atoi(ma)
	if err != nil {
		return false
	}
	y, _ := strconv.Atoi(mi)
	return x > major || x == major && y >= minor
}

// statementsSQL reads pg_stat_statements' entries for the current database
// (the view, its limit and the reset expression are formatted in). The
// columns are read through to_jsonb because postgres 13 renamed them
// (total_time became total_exec_time).
const statementsSQL = snapshotMarker + `
WITH s AS (
	SELECT s.queryid, s.query, s.calls, s.rows, s.shared_blks_hit, s.shared_blks_read,
	       COALESCE((to_jsonb(s) ->> 'total_exec_time')::float8, (to_jsonb(s) ->> 'total_time')::float8, 0) AS total_exec_ms
	FROM %[1]s s
	WHERE s.dbid = (SELECT oid FROM pg_database WHERE datname = current_database()) AND s.queryid IS NOT NULL
), g AS (
	SELECT queryid, COALESCE(min(query) FILTER (WHERE query <> '<insufficient privilege>'), min(query)) AS query, sum(calls)::bigint AS calls, sum(total_exec_ms) AS total_exec_ms,
	       sum(rows)::bigint AS rows, sum(shared_blks_hit)::bigint AS shared_blks_hit,
	       sum(shared_blks_read)::bigint AS shared_blks_read
	FROM s GROUP BY queryid
)
SELECT json_build_object(
	'statements', (SELECT json_agg(g ORDER BY g.total_exec_ms DESC, g.queryid)
	               FROM (SELECT * FROM g ORDER BY total_exec_ms DESC, queryid LIMIT %[2]d) g),
	'stats_reset', %[3]s
)::text`

// statsSnapshotSQL reads the whole snapshot as one JSON document, in one
// statement — so every part is read at the same instant — over either
// driver. Sizes come from pg_class.relpages rather than pg_relation_size,
// which would wait behind an ACCESS EXCLUSIVE lock on the table.
// pg_stat_all_indexes.last_idx_scan is read through to_jsonb so the query
// also runs on a postgres older than 16, which lacks it.
const statsSnapshotSQL = snapshotMarker + `
WITH rels AS (
	SELECT c.oid, n.nspname, c.relname, c.relkind, c.reltuples, c.relpages
	FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
	WHERE c.relkind IN ('r', 'p', 'm')
	  AND n.nspname <> 'information_schema' AND n.nspname !~ '^pg_'
	  AND NOT EXISTS (SELECT 1 FROM pg_depend d
	                  WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.deptype = 'e')
), bs AS (
	SELECT current_setting('block_size')::bigint AS block_size,
	       current_setting('server_version_num')::int AS version_num
)
SELECT json_build_object(
	'database', current_database(),
	'server_version_num', (SELECT version_num FROM bs),
	'taken_at', clock_timestamp(),
	'stats_reset', (SELECT stats_reset FROM pg_stat_database WHERE datname = current_database()),
	'tables', COALESCE((SELECT json_agg(t ORDER BY t.schema, t.name) FROM (
		SELECT r.nspname AS schema, r.relname AS name,
		       CASE r.relkind WHEN 'p' THEN 'partitioned' WHEN 'm' THEN 'materialized_view' ELSE 'table' END AS kind,
		       CASE WHEN r.reltuples > 0 OR (r.reltuples = 0 AND (SELECT version_num FROM bs) >= 140000)
		            THEN r.reltuples::bigint END AS estimated_rows,
		       r.relpages::bigint * (SELECT block_size FROM bs) AS size_bytes,
		       COALESCE(s.seq_scan, 0) AS seq_scan, COALESCE(s.seq_tup_read, 0) AS seq_tup_read,
		       COALESCE(s.idx_scan, 0) AS idx_scan, COALESCE(s.idx_tup_fetch, 0) AS idx_tup_fetch,
		       COALESCE(s.n_tup_ins, 0) AS n_tup_ins, COALESCE(s.n_tup_upd, 0) AS n_tup_upd,
		       COALESCE(s.n_tup_del, 0) AS n_tup_del, COALESCE(s.n_live_tup, 0) AS n_live_tup,
		       COALESCE(s.n_dead_tup, 0) AS n_dead_tup,
		       s.last_vacuum, s.last_autovacuum, s.last_analyze, s.last_autoanalyze
		FROM rels r LEFT JOIN pg_stat_all_tables s ON s.relid = r.oid) t), '[]'::json),
	'indexes', COALESCE((SELECT json_agg(x ORDER BY x.schema, x."table", x.name) FROM (
		SELECT ic.oid::bigint AS oid, r.nspname AS schema, r.relname AS "table", ic.relname AS name, am.amname AS method,
		       (SELECT COALESCE(json_agg(json_build_object(
		                   'column', a.attname,
		                   'expression', CASE WHEN i.indkey[k - 1] = 0 THEN pg_get_indexdef(i.indexrelid, k, true) END,
		                   'opclass', opc.opcname,
		                   'collation', coll.collname,
		                   'descending', (i.indoption[k - 1] & 1) <> 0,
		                   'nulls_first', (i.indoption[k - 1] & 2) <> 0) ORDER BY k), '[]'::json)
		        FROM generate_series(1, i.indnkeyatts) k
		        LEFT JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = i.indkey[k - 1] AND i.indkey[k - 1] <> 0
		        LEFT JOIN pg_opclass opc ON opc.oid = i.indclass[k - 1]
		        LEFT JOIN pg_collation coll ON coll.oid = i.indcollation[k - 1]) AS keys,
		       (SELECT COALESCE(json_agg(a.attname ORDER BY k), '[]'::json)
		        FROM generate_series(i.indnkeyatts + 1, i.indnatts) k
		        JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = i.indkey[k - 1]) AS "include",
		       COALESCE(pg_get_expr(i.indpred, i.indrelid, true), '') AS predicate,
		       i.indisunique AS "unique", i.indisprimary AS "primary", i.indisvalid AS valid,
		       COALESCE((to_jsonb(i) ->> 'indnullsnotdistinct')::boolean, false) AS nulls_not_distinct,
		       EXISTS (SELECT 1 FROM pg_stat_progress_create_index p WHERE p.index_relid = i.indexrelid) AS building,
		       ic.relkind = 'I' AS partitioned,
		       (SELECT con.conname FROM pg_constraint con
		        WHERE con.conindid = i.indexrelid AND con.conrelid = i.indrelid AND con.contype IN ('p', 'u', 'x')
		        LIMIT 1) AS "constraint",
		       pg_get_indexdef(i.indexrelid) AS definition,
		       ic.relpages::bigint * (SELECT block_size FROM bs) AS size_bytes,
		       COALESCE(si.idx_scan, 0) AS idx_scan, COALESCE(si.idx_tup_read, 0) AS idx_tup_read,
		       COALESCE(si.idx_tup_fetch, 0) AS idx_tup_fetch,
		       (to_jsonb(si) ->> 'last_idx_scan')::timestamptz AS last_idx_scan
		FROM pg_index i
		JOIN rels r ON r.oid = i.indrelid
		JOIN pg_class ic ON ic.oid = i.indexrelid
		JOIN pg_am am ON am.oid = ic.relam
		LEFT JOIN pg_stat_all_indexes si ON si.indexrelid = i.indexrelid
		WHERE NOT EXISTS (SELECT 1 FROM pg_inherits h WHERE h.inhrelid = i.indexrelid)) x), '[]'::json),
	'foreign_keys', COALESCE((SELECT json_agg(f ORDER BY f.schema, f."table", f.name) FROM (
		SELECT r.nspname AS schema, r.relname AS "table", con.conname AS name,
		       (SELECT json_agg(a.attname ORDER BY k.ord) FROM unnest(con.conkey) WITH ORDINALITY k(attnum, ord)
		        JOIN pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = k.attnum) AS columns,
		       rn.nspname AS ref_schema, rc.relname AS ref_table,
		       (SELECT json_agg(a.attname ORDER BY k.ord) FROM unnest(con.confkey) WITH ORDINALITY k(attnum, ord)
		        JOIN pg_attribute a ON a.attrelid = con.confrelid AND a.attnum = k.attnum) AS ref_columns,
		       CASE con.confdeltype WHEN 'r' THEN 'restrict' WHEN 'c' THEN 'cascade' WHEN 'n' THEN 'set null'
		            WHEN 'd' THEN 'set default' ELSE 'no action' END AS on_delete,
		       con.convalidated AS valid
		FROM pg_constraint con
		JOIN rels r ON r.oid = con.conrelid
		JOIN pg_class rc ON rc.oid = con.confrelid
		JOIN pg_namespace rn ON rn.oid = rc.relnamespace
		WHERE con.contype = 'f' AND con.conparentid = 0) f), '[]'::json),
	'extensions', COALESCE((SELECT json_agg(json_build_object('name', e.extname, 'version', e.extversion, 'schema', n.nspname)
	                                 ORDER BY e.extname)
	                        FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace), '[]'::json)

)::text`
