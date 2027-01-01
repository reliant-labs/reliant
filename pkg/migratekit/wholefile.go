package migratekit

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-migrate/migrate/v4/database"
	"github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/lib/pq"
)

// A MIGRATION AND ITS VERSION COMMIT TOGETHER.
//
// golang-migrate marks a version dirty, runs its file, and clears the mark. A
// process killed in between cannot clear it, so every later run was refused
// until a person repaired a schema that had nothing wrong with it. Worse,
// postgres does not notice that the client is gone while a statement waits for
// a lock: it could still get the lock and apply the file, so "dirty" did not
// even say whether the migration had run.
//
// So a file proven all-or-nothing (planFile) runs like this, each line a
// message of its own:
//
//	BEGIN; the version and its applied row
//	the file
//	COMMIT
//
// The dirty mark is never written before the file. A process that dies sends no
// COMMIT, so the schema has the migration and its version, or neither, and the
// next run goes on from there. Readers of the version are not blocked: they
// see the version before until the commit.
//
// The version is written FIRST because a file may SET LOCAL ROLE to one that
// cannot write it.
//
// What stays as it was: a file that fails with an error of its own is rolled
// back and marked dirty, and a file that is not proven runs the old way. So
// does a proven file with a statement postgres refuses in a transaction block
// (SQLSTATE 25001; SET TRANSACTION, for one): it is rolled back and run the old
// way, once.

// clientCheck makes postgres look every second whether the client of a running
// statement is still there (from version 14, and not on every system). The
// session of a killed run, and the run lock with it, is then gone within that
// time instead of when its lock wait ends. It lasts for the transaction, and
// leaves a value the database already has alone.
const clientCheck = `SELECT set_config('client_connection_check_interval', '1s', true) WHERE current_setting('client_connection_check_interval') = '0'`

// versionTableOf is golang-migrate's version table as its driver, which filled
// in cfg, names it: the schema and the table.
func versionTableOf(cfg *postgres.Config) (schema, table string) {
	if !cfg.MigrationsTableQuoted {
		return cfg.SchemaName, cfg.MigrationsTable
	}
	table = strings.Trim(cfg.MigrationsTable, `"`)
	if s, t, ok := strings.Cut(table, `"."`); ok {
		return s, t
	}
	return cfg.SchemaName, table
}

// commitsWithItsVersion reports whether body runs in one transaction with its
// version. A file that names the version table is left to the old way, where
// the version is written after it.
func (g *lockGuard) commitsWithItsVersion(body []byte) bool {
	if g.versionTable == "" || !g.atomic {
		return false
	}
	plan := planFile(body)
	if !plan.atomic || len(plan.creates) > 0 {
		return false
	}
	for _, s := range splitStatements(string(body)) {
		for _, t := range s {
			if identTok(t) && t.text == g.versionTable {
				return false
			}
		}
	}
	return true
}

// runWhole runs the migration in flight in one transaction with its version,
// again when its lock times out. The schema is clean at g.prev until the
// commit.
func (g *lockGuard) runWhole(body []byte) error {
	ctx := context.Background()
	name := g.migrationName()
	backoff := g.limits.RetryBackoff
	for attempt := 1; ; attempt++ {
		reached, err := g.tryWhole(ctx, body)
		if err == nil {
			g.committed = true
			return nil
		}
		if connectionLost(err) {
			_ = g.conn.Raw(func(any) error { return driver.ErrBadConn })
			if reached == atCommit {
				return &CommitUnknownError{Version: uint(g.version), Name: name, Err: driverCause(err)}
			}
			g.log.WarnContext(ctx, "the connection was lost in a migration; nothing of it is applied, the schema stays clean at the version before it, and the next run runs it again",
				"migration", name, "version", g.prev, "error", err.Error())
			return err
		}
		if _, rerr := g.conn.ExecContext(ctx, "ROLLBACK"); rerr != nil {
			return errors.Join(err, fmt.Errorf("roll back migration %s: %w", name, rerr))
		}
		switch {
		case isLockTimeout(err):
			if attempt >= g.limits.LockAttempts {
				return &LockTimeoutError{Version: uint(g.version), Name: name, Attempts: attempt, Timeout: g.lock, Err: lockTimeoutCause(err)}
			}
			backoff = g.waitToRetry(name, attempt, g.limits.LockAttempts, backoff, err)
		case isStatementTimeout(err):
			g.log.WarnContext(ctx, "migration cancelled by its statement timeout; nothing of it is applied, and the schema is at the version before it",
				"migration", name, "version", g.prev, "error", err.Error())
			return err
		case reached == beforeFile:
			return err // Not the file's error.
		case reached == inFile && postgresError(err).Code == "25001": // active_sql_transaction
			g.log.WarnContext(ctx, "postgres refuses a statement of the migration in a transaction block; running the file without one, so a run killed in it leaves the schema dirty",
				"migration", name, "error", err.Error())
			return g.runMarked(body)
		default:
			if serr := g.Driver.SetVersion(g.version, true); serr != nil {
				return errors.Join(err, fmt.Errorf("mark the schema dirty at version %d: %w", g.version, serr))
			}
			return err
		}
	}
}

// runMarked is the old way: the dirty mark, then the file. SetVersion clears
// the mark when it finished.
func (g *lockGuard) runMarked(body []byte) error {
	if err := g.Driver.SetVersion(g.version, true); err != nil {
		return err
	}
	return g.runWithRetry(body)
}

// wholeStep is how far an attempt came.
type wholeStep int

const (
	beforeFile wholeStep = iota
	inFile
	atCommit // COMMIT was sent; a deferred constraint fails here.
)

// tryWhole is one attempt. An error leaves the transaction open.
func (g *lockGuard) tryWhole(ctx context.Context, body []byte) (wholeStep, error) {
	if _, err := g.conn.ExecContext(ctx, "BEGIN"); err != nil {
		return beforeFile, err
	}
	if _, err := g.optional(ctx, clientCheck); err != nil {
		return beforeFile, err
	}
	// Not TRUNCATE, which golang-migrate uses: it would make every reader of
	// the version wait for the migration.
	if _, err := g.conn.ExecContext(ctx, fmt.Sprintf("DELETE FROM %[1]s; INSERT INTO %[1]s (version, dirty) VALUES (%[2]d, false)",
		pq.QuoteIdentifier(g.versionSchema)+"."+pq.QuoteIdentifier(g.versionTable), g.version)); err != nil {
		return beforeFile, fmt.Errorf("record version %d: %w", g.version, err)
	}
	if q := g.appliedRow(g.version); q != "" {
		refused, err := g.optional(ctx, q)
		if err != nil {
			return beforeFile, err
		}
		if refused != nil {
			g.notRecorded(ctx, g.version, refused)
		}
	}
	if err := g.Driver.Run(bytes.NewReader(body)); err != nil {
		return inFile, err
	}
	if _, err := g.conn.ExecContext(ctx, "COMMIT"); err != nil {
		return atCommit, database.Error{OrigErr: err, Err: "migration failed", Query: body}
	}
	return atCommit, nil
}

// optional runs a statement of the open transaction that postgres may refuse
// without failing the migration.
func (g *lockGuard) optional(ctx context.Context, query string) (refused, err error) {
	if _, err := g.conn.ExecContext(ctx, "SAVEPOINT forge_migrate"); err != nil {
		return nil, err
	}
	if _, refused = g.conn.ExecContext(ctx, query); refused != nil {
		if _, err := g.conn.ExecContext(ctx, "ROLLBACK TO SAVEPOINT forge_migrate"); err != nil {
			return nil, errors.Join(refused, err)
		}
	}
	_, err = g.conn.ExecContext(ctx, "RELEASE SAVEPOINT forge_migrate")
	return refused, err
}

// checkCommitted reads back the version a migration was committed with.
func (g *lockGuard) checkCommitted(version int) error {
	at, dirty, err := g.Driver.Version()
	if err != nil {
		return err
	}
	if at != version || dirty {
		return fmt.Errorf("migration %s was committed, but the schema is at version %d (dirty %t)", g.migrationName(), at, dirty)
	}
	return nil
}

// connectionLost reports whether err ended the session, so that it is not known
// what postgres did with the last message. Every error postgres did not send is
// one.
func connectionLost(err error) bool {
	pg := postgresError(err)
	return pg == nil || pg.Severity == "FATAL" || pg.Severity == "PANIC" ||
		pg.SeverityUnlocalized == "FATAL" || pg.SeverityUnlocalized == "PANIC" || strings.HasPrefix(pg.Code, "08")
}

// driverCause is err without golang-migrate's wrapper, which pgxErrors would
// rebuild and lose the error around it.
func driverCause(err error) error {
	var dbErr database.Error
	if errors.As(err, &dbErr) {
		return dbErr.OrigErr
	}
	return err
}

// CommitUnknownError is a run that lost its connection while a migration was
// committed, and could not go on over a new one. The migration and its version
// are both applied or both not, and the schema is clean, so running again goes
// on from what the database says.
type CommitUnknownError struct {
	Version uint
	Name    string
	// Err is the lost connection.
	Err error
}

func (e *CommitUnknownError) Error() string {
	return fmt.Sprintf("the connection was lost while migration %s was committed, so it is not known whether it was applied. It was applied whole or not at all, and the schema is clean at version %d or at the one before it: running again goes on from there: %v",
		e.Name, e.Version, e.Err)
}

func (e *CommitUnknownError) Unwrap() error { return e.Err }

// reconnectWait is how long a run waits for a new connection after a lost
// COMMIT; a test shortens it. A run does so at most reconnects times.
var reconnectWait = 30 * time.Second

const reconnects = 3

// goOn runs run under the run lock. When a COMMIT's answer was lost, it opens a
// new session, takes the lock there and runs it again: run reads the version
// first, so it goes on after a migration that was committed and runs one that
// was not.
func (mg *Migrator) goOn(ctx context.Context, run func(context.Context) (Result, error)) (Result, error) {
	var first *Result
	for lost := 0; ; lost++ {
		var res Result
		err := withRunLock(ctx, mg.conn, func() (err error) {
			res, err = run(ctx)
			return err
		})
		if first != nil {
			res.Before = first.Before
			if first.Adopted != nil {
				res.Adopted = first.Adopted
			}
			res.Changed = res.Changed || (err == nil && res.After != first.Before)
		}
		var unknown *CommitUnknownError
		if !errors.As(err, &unknown) || mg.reopen == nil || lost == reconnects {
			return res, err
		}
		mg.run.logger().WarnContext(ctx, "the connection was lost while a migration was committed; opening a new one to read whether it was applied",
			"migration", unknown.Name, "error", unknown.Err.Error())
		if rerr := mg.reconnect(ctx); rerr != nil {
			return res, errors.Join(err, fmt.Errorf("reconnect to read the version: %w", rerr))
		}
		if first == nil {
			first = &res
		}
	}
}

// reconnect replaces the Migrator's lost session.
func (mg *Migrator) reconnect(ctx context.Context) error {
	_, _ = mg.m.Close()
	deadline := time.Now().Add(reconnectWait)
	for {
		attempt, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := mg.pool.PingContext(attempt)
		cancel()
		if err == nil {
			break
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return err
		}
		time.Sleep(500 * time.Millisecond)
	}
	next, err := mg.reopen(ctx)
	if err != nil {
		return err
	}
	mg.m, mg.conn = next.m, next.conn
	return nil
}

// reopenOn makes the Migrator able to replace its session with another one of
// pool.
func (mg *Migrator) reopenOn(pool *sql.DB, reopen func(context.Context) (*Migrator, error)) {
	mg.pool, mg.reopen = pool, reopen
}
