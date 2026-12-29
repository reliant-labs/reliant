package migratekit

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"slices"
	"strings"
)

// AN INTERRUPTED INDEX MIGRATION IS RUN AGAIN, NOT REPAIRED.
//
// CREATE and DROP INDEX CONCURRENTLY run outside a transaction, in several
// commits with waits between them. Interrupted in one (the pod is killed, the
// lock times out, the connection drops), they leave the index INVALID. The
// migration used to leave the schema dirty as well, and every later run
// refused it until a person forced the version, although running the file
// again is all the repair it needs.
//
// So a file that is nothing but
//
//	DROP INDEX CONCURRENTLY IF EXISTS one_index
//	CREATE [UNIQUE] INDEX CONCURRENTLY IF NOT EXISTS name ON table …
//
// runs with the schema left CLEAN at the version before it: the dirty mark is
// not written, because a process that is killed cannot take it back. The
// version is recorded only once the catalog shows the file's result, an index
// that is gone or one that is on its table and valid. IF [NOT] EXISTS is what
// makes the second run safe when the first one died after its last commit.
//
// Only an interruption is treated this way. An error the statement itself
// earned (duplicate values under a unique index) marks the schema dirty, as
// in any other file, and a schema that is dirty is refused as it always was:
// nothing here clears a dirty mark.

// An indexFile is a migration file of one of the two forms above.
type indexFile struct {
	// create is the index a build is for; nil for a drop.
	create *createIndexTarget
	// schema ("" when the file names none) and name are the index a drop is
	// for.
	schema, name string
}

// indexFileOf reads a file's statements as an indexFile, nil when they are
// anything else.
func indexFileOf(stmts [][]sqlTok) *indexFile {
	if len(stmts) != 1 || !namesAsWritten(stmts[0]) {
		return nil
	}
	s := stmts[0]
	if rest, ok := cutWords(s, "drop", "index", "concurrently", "if", "exists"); ok {
		switch {
		case len(rest) == 1 && identTok(rest[0]):
			return &indexFile{name: rest[0].text}
		case len(rest) == 3 && identTok(rest[0]) && rest[1].kind == tokPunct && rest[1].text == "." && identTok(rest[2]):
			return &indexFile{schema: rest[0].text, name: rest[2].text}
		}
		return nil
	}
	rest, ok := cutWords(s, "create")
	if !ok {
		return nil
	}
	if r, unique := cutWords(rest, "unique"); unique {
		rest = r
	}
	if _, ok := cutWords(rest, "index", "concurrently", "if", "not", "exists"); !ok {
		return nil
	}
	if t, ok := createIndexOf(s); ok {
		return &indexFile{create: &t}
	}
	return nil
}

func cutWords(s []sqlTok, words ...string) ([]sqlTok, bool) {
	if len(s) < len(words) {
		return nil, false
	}
	for i, w := range words {
		if !s[i].isWord(w) {
			return nil, false
		}
	}
	return s[len(words):], true
}

// namesAsWritten reports whether the names before a statement's first
// parenthesis are the ones postgres stores. It cuts a name to 63 bytes, and
// folds an unquoted one beyond ASCII by the database's own rules; looking such
// a name up would miss the index.
func namesAsWritten(s []sqlTok) bool {
	for _, t := range s {
		if t.kind == tokPunct && t.text == "(" {
			break
		}
		if t.kind == tokPunct && t.text == "&" {
			return false // U&"…", a name with escapes in it
		}
		if !identTok(t) {
			continue
		}
		if len(t.text) > 63 {
			return false
		}
		if t.kind == tokWord && strings.ContainsFunc(t.text, func(r rune) bool { return r >= 0x80 }) {
			return false
		}
	}
	return true
}

// scanIndexFiles finds the indexFiles among the migrations in source.
func scanIndexFiles(fsys fs.FS, dir string, source sourceSet) (map[uint]*indexFile, error) {
	out := map[uint]*indexFile{}
	for _, m := range source {
		b, err := fs.ReadFile(fsys, path.Join(dir, m.Name))
		if err != nil {
			return nil, fmt.Errorf("read embedded migration %s: %w", m.Name, err)
		}
		if f := planFile(b).index; f != nil {
			out[m.Version] = f
		}
	}
	return out, nil
}

// qualified reports whether the file means the same index whatever the
// session's search_path is.
func (f *indexFile) qualified() bool {
	if f.create != nil {
		return f.create.qualified
	}
	return f.schema != ""
}

// A foundRelation is something in the database that has an indexFile's name.
type foundRelation struct {
	// name is schema-qualified and quoted.
	name string
	// table is the table an index is on, "" for anything but an index.
	table string
	// ours is, for a build, whether the index is on the file's table.
	ours  bool
	valid bool
}

// find returns what has the file's name where postgres would look for it: for
// a build the schema of its table, for a drop the schema the file names or
// every schema of the search path.
func (f *indexFile) find(ctx context.Context, conn *sql.Conn) ([]foundRelation, error) {
	const cols = `SELECT quote_ident(n.nspname) || '.' || quote_ident(c.relname),
  coalesce((SELECT quote_ident(tn.nspname) || '.' || quote_ident(tc.relname)
    FROM pg_class tc JOIN pg_namespace tn ON tn.oid = tc.relnamespace WHERE tc.oid = i.indrelid), ''),
  coalesce(i.indisvalid, false), `
	const from = `
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_index i ON i.indexrelid = c.oid
WHERE c.relname = $1 AND `
	var (
		query string
		args  []any
	)
	switch {
	case f.create != nil:
		query = cols + `coalesce(i.indrelid = to_regclass($2), false)` + from +
			`c.relnamespace = (SELECT t.relnamespace FROM pg_class t WHERE t.oid = to_regclass($2))`
		args = []any{f.create.index, f.create.table}
	case f.schema != "":
		query, args = cols+`false`+from+`n.nspname = $2`, []any{f.name, f.schema}
	default:
		query, args = cols+`false`+from+`n.nspname = ANY (current_schemas(true))`, []any{f.name}
	}
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("look for the migration's index: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []foundRelation
	for rows.Next() {
		var r foundRelation
		if err := rows.Scan(&r.name, &r.table, &r.valid, &r.ours); err != nil {
			return nil, fmt.Errorf("look for the migration's index: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("look for the migration's index: %w", err)
	}
	return out, nil
}

// invalid returns the names of the INVALID indexes the file is for.
func (f *indexFile) invalid(ctx context.Context, conn *sql.Conn) ([]string, error) {
	found, err := f.find(ctx, conn)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range found {
		if r.table != "" && !r.valid && (f.create == nil || r.ours) {
			out = append(out, r.name)
		}
	}
	return out, nil
}

// schemaPath is the schemas a name without one is looked up in.
func schemaPath(ctx context.Context, conn *sql.Conn) (string, error) {
	var p string
	if err := conn.QueryRowContext(ctx, "SELECT current_schemas(true)::text").Scan(&p); err != nil {
		return "", fmt.Errorf("read the session's schemas: %w", err)
	}
	return p, nil
}

// repeatable returns the indexFile at version when running it again means the
// same as running it now, and nil when the migration is to run as any other.
//
// Two files are the latter although their text qualifies, both for a name
// without a schema. When an earlier migration of this run changed the schemas
// it is looked up in, the next run's session would look elsewhere. And when
// several schemas of the search path hold the name of a drop, the second run
// would drop the next one.
func (g *lockGuard) repeatable(ctx context.Context, version int) (*indexFile, error) {
	f := g.indexFiles[uint(version)]
	if f == nil || f.qualified() {
		return f, nil
	}
	now, err := schemaPath(ctx, g.conn)
	if err != nil {
		return nil, err
	}
	if now != g.schemas {
		return nil, nil
	}
	if f.create == nil {
		found, err := f.find(ctx, g.conn)
		if err != nil {
			return nil, err
		}
		if len(found) > 1 {
			return nil, nil
		}
	}
	return f, nil
}

// runIndexFile runs the indexFile in flight, retrying it when its lock times
// out.
func (g *lockGuard) runIndexFile(f *indexFile, body []byte) error {
	ctx := context.Background()
	name := g.migrationName()
	backoff := g.limits.RetryBackoff
	for attempt := 1; ; attempt++ {
		err := g.tryIndexFile(ctx, name, f, body)
		if err == nil {
			return nil
		}
		if !isLockTimeout(err) || attempt >= g.limits.LockAttempts {
			return g.indexFileFailed(ctx, name, f, attempt, err)
		}
		backoff = g.waitToRetry(name, attempt, g.limits.LockAttempts, backoff, err)
	}
}

// tryIndexFile runs the file once and checks that the database shows its
// result. A build first drops the INVALID index an earlier attempt or an
// earlier run left on its table, which IF NOT EXISTS would keep.
func (g *lockGuard) tryIndexFile(ctx context.Context, name string, f *indexFile, body []byte) error {
	if f.create != nil {
		if err := g.dropOwned(ctx, []createIndexTarget{*f.create}); err != nil {
			return err
		}
	}
	if err := g.Driver.Run(bytes.NewReader(body)); err != nil {
		return err
	}
	found, err := f.find(ctx, g.conn)
	if err != nil {
		return err
	}
	if f.create == nil {
		if len(found) > 0 {
			return fmt.Errorf("migration %s ran, but %s still exists; running again drops it", name, found[0].name)
		}
		return nil
	}
	if len(found) == 0 {
		return fmt.Errorf("migration %s ran, but index %s on %s does not exist; running again builds it", name, f.create.index, f.create.table)
	}
	switch r := found[0]; {
	case r.ours && !r.valid:
		return fmt.Errorf("migration %s ran, but index %s is INVALID; running again rebuilds it", name, r.name)
	case !r.ours && r.table != "":
		g.log.WarnContext(ctx, "the migration built no index: postgres skipped it, because an index of that name exists on another table",
			"migration", name, "index", r.name, "table", f.create.table, "exists_on", r.table)
	case !r.ours:
		g.log.WarnContext(ctx, "the migration built no index: postgres skipped it, because something that is not an index has that name",
			"migration", name, "table", f.create.table, "exists", r.name)
	}
	return nil
}

// indexFileFailed ends an indexFile that did not finish. The schema is still
// clean at the version before it, and stays so when the file was interrupted;
// any other error writes the dirty mark the run did not.
func (g *lockGuard) indexFileFailed(ctx context.Context, name string, f *indexFile, attempts int, cause error) error {
	if !interrupted(cause) {
		if err := g.Driver.SetVersion(g.version, true); err != nil {
			return errors.Join(cause, fmt.Errorf("mark the schema dirty at version %d: %w", g.version, err))
		}
		return cause
	}
	timeout := lockTimeoutCause(cause)
	if f.create != nil && timeout != nil {
		// One more try, as in exhausted: the blocker may have ended since.
		_ = g.dropOwned(ctx, []createIndexTarget{*f.create})
	}
	// After a lost connection this fails too, and the next run looks again.
	invalid, err := f.invalid(ctx, g.conn)
	if timeout != nil {
		lerr := &LockTimeoutError{Version: uint(g.version), Name: name, Attempts: attempts, Timeout: g.lock,
			Err: timeout, Drop: f.create == nil, Leftover: invalid}
		if err != nil {
			return errors.Join(lerr, err)
		}
		return lerr
	}
	g.log.WarnContext(ctx, "index migration did not finish; the schema stays clean at the version before it, and the next run runs it again",
		"migration", name, "version", g.prev, "invalid_indexes", strings.Join(invalid, ", "), "error", cause.Error())
	return cause
}

// interrupted reports whether err stopped a statement from outside: a timeout,
// a deadlock, a cancelled or ended session, or a lost connection, which is
// every error that is not postgres's own.
func interrupted(err error) bool {
	pg := postgresError(err)
	if pg == nil {
		return true
	}
	switch pg.Code {
	case "55P03", // lock_not_available
		"57014", // query_canceled, statement_timeout included
		"40P01", // deadlock_detected
		"57P01", // admin_shutdown
		"57P02", // crash_shutdown
		"57P03": // cannot_connect_now
		return true
	}
	return strings.HasPrefix(pg.Code, "08") // connection exceptions, PgBouncer's included
}

// warnInvalidIndexes logs one line when pending migrations are for indexes
// that are INVALID now, which is what an interrupted run leaves behind.
// Informational: a lookup that fails does not fail the run.
func (mg *Migrator) warnInvalidIndexes(ctx context.Context, before State) {
	if before.Dirty {
		return // The run is about to be refused.
	}
	var migrations, indexes []string
	for _, m := range mg.source {
		f := mg.indexFiles[m.Version]
		if f == nil || (before.Applied && m.Version <= before.Version) {
			continue
		}
		invalid, err := f.invalid(ctx, mg.conn)
		if err != nil {
			return
		}
		if len(invalid) == 0 {
			continue
		}
		migrations = append(migrations, m.Name)
		for _, ix := range invalid {
			if !slices.Contains(indexes, ix) {
				indexes = append(indexes, ix)
			}
		}
	}
	if len(indexes) == 0 {
		return
	}
	log := mg.run.Logger
	if log == nil {
		log = slog.Default()
	}
	log.WarnContext(ctx, "pending migrations build or drop indexes that are INVALID now, probably left by an interrupted run",
		"indexes", strings.Join(indexes, ", "), "migrations", strings.Join(migrations, ", "))
}
