// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/XSAM/otelsql"
	_ "github.com/jackc/pgx/v5/stdlib"
	"go.opentelemetry.io/otel/attribute"

	"github.com/reliant-labs/forge/pkg/observe/dbtrace"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/serverkit"

	"github.com/reliant-labs/reliant/internal/dbconn"
	"github.com/reliant-labs/reliant/internal/logging"
)

type DatabaseDriver string

const (
	DriverPostgres DatabaseDriver = "postgres"
)

// MigrationPolicy decides what a process does about the schema when it opens
// the database. Exactly one process per database may hold MigrateApply.
//
// Every server used to migrate on open, which is safe for a single process and
// wrong for the deployment we actually run: api-server, temporal-worker and
// gateway all start at once against one Postgres, so goose in each of them
// raced goose in the others. The losers failed on their own success — two
// concurrent CREATE TABLEs collide in the catalog (duplicate key ...
// pg_type_typname_nsp_index) rather than reporting "already exists", and the
// next migration reports `column "seq" of relation "messages" already exists`.
// Both are startup crashes caused purely by the second migrator existing.
//
// Making the DDL idempotent would not have fixed it: CREATE TABLE IF NOT
// EXISTS still races on the same catalog index because the existence check is
// not taken under a lock, and a migration like 20260802000000_add_message_seq
// is a backfill plus an ADD CONSTRAINT — there is no "if not exists" spelling
// of it that stays correct when two processes interleave.
//
// forge's migrator, which replaced goose, takes a run lock, so two migrators
// now take turns instead of colliding (Migrate). One
// owner is still the model: the waiters need no DDL rights, and there is one
// place to look when a migration fails.
type MigrationPolicy int

const (
	// MigrateApply owns the schema: it applies every pending migration on
	// open (Migrate). This is the zero value so that any single-process
	// caller (the CLI, tests) keeps migrating itself by default — a lone
	// process that waited for a migrator would wait forever.
	MigrateApply MigrationPolicy = iota

	// MigrateWait does not migrate. It blocks on open until every embedded
	// migration is recorded applied, then proceeds. Waiting rather than
	// skipping is the point: a process that read a stale schema would fail
	// later, deep in a query, instead of here with a clear message.
	MigrateWait
)

type DatabaseConfig struct {
	Driver  DatabaseDriver
	DataDir string
	URL     string

	// DirectURL is an optional second connection string for the SAME
	// database, used only for work that needs a Postgres session to itself —
	// today, dblock's session-level advisory locks (Open's sessions pool, the
	// app's Sessions node).
	//
	// Set it when URL points at a transaction-pooling PgBouncer. Behind one,
	// consecutive statements on a single client connection can run on
	// different server backends, so a session lock taken by one statement is
	// held by a backend the caller no longer owns: the unlock lands elsewhere
	// and fails, and any other client that is later handed that backend
	// re-enters the "held" lock and believes it won. DirectURL must reach a
	// backend that stays the caller's for as long as the connection is open —
	// Postgres itself, or a session-mode pool.
	//
	// Empty means URL already has session semantics, which is true of every
	// deployment that does not run a transaction pooler.
	//
	// Migrations run here too when it is set (MigrationURL): forge's migrator
	// holds session-level advisory locks for the length of a run.
	DirectURL string

	// Migrate defaults to MigrateApply; see MigrationPolicy.
	Migrate MigrationPolicy

	// Pool is how the process sizes its pool and waits on the database.
	Pool Pool
}

// Pool is how a process sizes its connection pool and waits on its database:
// the tuning half of its config's DatabaseConfig. A zero field takes its
// default.
type Pool struct {
	// MaxOpenConns and MaxIdleConns size the pool; 0 is 25 / 20 (a server
	// always passes db_config.proto's values, whose defaults are the same
	// 25 / 20). Dev caps
	// them low: the dev Postgres is SHARED by N parallel stacks (one per git
	// worktree), and reliant's api + worker pools count against the same
	// instance's max_connections alongside control-plane's services.
	MaxOpenConns int
	MaxIdleConns int

	// ConnectTimeout is the total time startup keeps retrying a
	// database that is not up yet (a pooler or primary starting beside this
	// process). Open's two pools share it (sessionPoolTimeout). Zero means
	// serverkit.DefaultDBConnectTimeout. It must stay inside the deployment's
	// startup probe window.
	ConnectTimeout time.Duration

	// SchemaWait bounds how long a MigrateWait process waits for the schema;
	// 0 is DefaultSchemaWait.
	SchemaWait time.Duration

	// KeepIdleWarm keeps MaxIdleConns connections open and idle (see
	// keepIdleWarm). Servers set it; a one-shot CLI process does not, since
	// it would only pay for connections it never uses.
	KeepIdleWarm bool
}

// Pool defaults, for a zero Pool field.
//
// The idle default is what keepIdleWarm holds dialled, and it is sized for a
// chat open: the snapshot fans out about ten reads at once while the page's
// other reads (GetChat, approvals, the execution tree, ...) land beside it.
// At 10 the open regularly found the warm set used up and dialled the rest
// itself: prod db.connect spans on StreamChatUpdates, p50 58ms / p95 125ms,
// 61 in 24h (2026-11-04). Behind PgBouncer these are client connections,
// which cost the instance nothing (transaction mode: server connections are
// capped by the pooler's max_db_connections), and six pods at 20 are well
// inside its max_client_conn of 1000.
//
// db_config.proto's defaults must say the same: a server always passes its
// config's values, so orDefault never sees a zero there. When only this
// constant moved to 20, prod kept running the config's 10.
const (
	defaultMaxOpenConns = 25
	defaultMaxIdleConns = 20
)

func orDefault(v, def int) int {
	if v > 0 {
		return v
	}
	return def
}

func ParseDatabaseDriver(raw string) (DatabaseDriver, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(DriverPostgres):
		return DriverPostgres, nil
	default:
		return "", fmt.Errorf("invalid DATABASE_DRIVER %q (expected postgres)", raw)
	}
}

// Open opens the database cfg names: forge's client over the serving pool
// (ConnectWithConfig, which migrates or waits per cfg.Migrate), and sessions,
// the pool work that needs a Postgres session to itself takes its connections
// from. sessions is DirectURL's pool when cfg names one, a second pool the
// caller closes beside the client; otherwise it IS the client's pool
// (client.DB()), which then has session semantics already, and closing the
// client closes it.
func Open(cfg DatabaseConfig) (client *orm.Client, sessions *sql.DB, err error) {
	start := time.Now()
	pool, err := ConnectWithConfig(cfg)
	if err != nil {
		return nil, nil, err
	}
	client, err = orm.NewClientWithDB(pool, "postgres")
	if err != nil {
		_ = pool.Close()
		return nil, nil, fmt.Errorf("orm client: %w", err)
	}
	if cfg.DirectURL == "" {
		return client, pool, nil
	}
	sessions, err = openSessionPool(cfg.DirectURL, serverkit.ConnectPolicy{Timeout: sessionPoolTimeout(cfg.Pool.ConnectTimeout, time.Since(start))})
	if err != nil {
		_ = client.Close()
		return nil, nil, err
	}
	return client, sessions, nil
}

func ConnectWithConfig(cfg DatabaseConfig) (*sql.DB, error) {
	switch cfg.Driver {
	case DriverPostgres:
		return connectPostgres(cfg)
	default:
		return nil, fmt.Errorf("unsupported database driver: %s", cfg.Driver)
	}
}

func connectPostgres(cfg DatabaseConfig) (*sql.DB, error) {
	logging.Info("Opening Postgres database")

	// serverkit.OpenDB opens the pgx pool so that it rides through a pooler's
	// rollout — cfg.URL is PgBouncer in a deployment: a statement a draining
	// PgBouncer refused ("FATAL: server shutting down", 08P01) runs again on
	// another connection instead of failing the caller, and closing a
	// connection the pooler already dropped is not reported as an error. It
	// retries the first ping with capped backoff: a database that comes up
	// seconds after its clients is a wait, not a crash loop.
	//
	// Pool settings: cfg.Pool (see Pool). Dev sets
	// RELIANT_DB_MAX_OPEN_CONNS=8 / RELIANT_DB_MAX_IDLE_CONNS=2 (control-plane
	// deploy/kcl/dev/main.k _reliant_host_config); prod sets neither and runs
	// db_config.proto's defaults, 25/20.
	db, err := serverkit.OpenDB(context.Background(), "pgx", cfg.URL,
		serverkit.DBPoolTuning{
			MaxOpenConns:    orDefault(cfg.Pool.MaxOpenConns, defaultMaxOpenConns),
			MaxIdleConns:    orDefault(cfg.Pool.MaxIdleConns, defaultMaxIdleConns),
			ConnMaxLifetime: 30 * time.Minute,
		},
		serverkit.ConnectPolicy{Timeout: cfg.Pool.ConnectTimeout, Logger: slog.Default()})
	if err != nil {
		return nil, fmt.Errorf("failed to connect to postgres database: %w", err)
	}

	if cfg.Pool.KeepIdleWarm {
		go keepIdleWarm(db, min(orDefault(cfg.Pool.MaxIdleConns, defaultMaxIdleConns), orDefault(cfg.Pool.MaxOpenConns, defaultMaxOpenConns)), idleWarmInterval)
	}

	// Register OTel for DB stats metrics
	if _, regErr := otelsql.RegisterDBStatsMetrics(db, otelsql.WithAttributes(attribute.String("db.system", "postgresql"))); regErr != nil {
		logging.Warn("Failed to register DB stats metrics", "error", regErr)
	}

	switch cfg.Migrate {
	case MigrateWait:
		if err := WaitForSchema(db, cfg.Pool.SchemaWait); err != nil {
			if closeErr := db.Close(); closeErr != nil {
				logging.Error("Failed to close postgres database after schema wait failure", "error", closeErr)
			}
			return nil, err
		}
	default:
		logging.Debug("Applying database migrations...")
		res, err := Migrate(context.Background(), cfg.MigrationURL())
		if err != nil {
			logging.Error("Failed to apply migrations", "error", err)
			if closeErr := db.Close(); closeErr != nil {
				logging.Error("Failed to close postgres database after migration failure", "error", closeErr)
			}
			return nil, fmt.Errorf("failed to apply migrations: %w", err)
		}
		logMigrateResult(slog.Default(), res)
	}

	logging.Info("Database ready", "driver", DriverPostgres)
	return db, nil
}

// sessionPoolMaxOpen bounds the DirectURL pool. Each session-scoped caller
// holds one connection for as long as its session state must live (the worktree
// sweep holds its lock for one pass), and there is one such caller per process
// today; the second slot keeps a slow release from blocking the next attempt.
const sessionPoolMaxOpen = 2

// sessionPoolMinTimeout is what the session pool gets when opening the serving
// pool took all of ConnectTimeout: time for two tries.
const sessionPoolMinTimeout = 30 * time.Second

// sessionPoolTimeout is what is left of connectTimeout, the one limit for both
// pools, once opening the serving pool (its schema wait or migrations included)
// took spent. A full limit for each would add up to the whole rollout's.
func sessionPoolTimeout(connectTimeout, spent time.Duration) time.Duration {
	if connectTimeout <= 0 {
		connectTimeout = serverkit.DefaultDBConnectTimeout
	}
	return max(connectTimeout-spent, sessionPoolMinTimeout)
}

// openSessionPool opens the pool DatabaseConfig.DirectURL names. It keeps no
// idle connections: a caller takes one, holds it exactly as long as its session
// state must live, and closes it, so between uses the pool costs the database
// nothing. It runs one statement so a wrong DirectURL fails startup, not the
// first sweep an hour later.
//
// PgBouncer has few server connections for this pool, and a job in another
// process can hold one for minutes. A client past them logs in, and its first
// statement waits: with a single try of 15s, two pods of the v1.90.0 rollout
// failed their first start (2026-12-30). So a try that gets no connection is
// repeated within policy's Timeout, with a log line for each. A refusal that
// waiting does not change (a wrong password, no such database) is returned at
// once.
func openSessionPool(url string, policy serverkit.ConnectPolicy) (*sql.DB, error) {
	pool, err := dbtrace.Open("pgx", url)
	if err != nil {
		return nil, fmt.Errorf("failed to open the direct (session) database pool: %w", err)
	}
	pool.SetMaxOpenConns(sessionPoolMaxOpen)
	pool.SetMaxIdleConns(0)

	policy.Name = "direct (session) database pool"
	policy.LogEvery = time.Nanosecond // every failed try
	if policy.AttemptTimeout == 0 {
		// Longer than the default: a new try goes to the back of PgBouncer's queue.
		policy.AttemptTimeout = 15 * time.Second
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var refused error
	err = serverkit.RetryConnect(ctx, policy, func(ctx context.Context) error {
		// Not a ping: pgx reports every failed one as "driver: bad connection".
		_, err := pool.ExecContext(ctx, "SELECT 1")
		if err != nil && !noConnectionYet(err) {
			refused = err
			stop()
		}
		return err
	})
	if refused != nil {
		err = refused
	}
	if err != nil {
		_ = pool.Close()
		return nil, fmt.Errorf("failed to connect to the direct (session) database URL: %w", err)
	}
	return pool, nil
}

// noConnectionYet reports whether err means that no connection could be had,
// which a later try may change. pgx wraps a refused login in the error it also
// uses for an unreachable server, so the login's SQLSTATE is read first; and
// PgBouncer refuses an unknown database or login with the SQLSTATE of its "try
// again later", so those go by their text.
func noConnectionYet(err error) bool {
	for _, final := range []string{"no such database", "no such user", "password authentication failed"} {
		if strings.Contains(err.Error(), final) {
			return false
		}
	}
	return errors.Is(err, context.DeadlineExceeded) || dbconn.Unavailable(err)
}

// idleWarmInterval is how often keepIdleWarm tops the pool up. Short: a
// burst past MaxIdleConns closes the excess, and ConnMaxLifetime retires
// connections dialled together at about the same moment, so the warm set can
// empty between checks, and the next chat open pays each dial. A check that
// finds the set full is one Stats() call.
const idleWarmInterval = 2 * time.Second

// keepIdleWarm holds the pool at n idle connections until db is closed.
// TODO(forge pin bump): forge's serverkit now owns this as DBPoolTuning.SpareConns; set it in connectPostgres and delete keepIdleWarm/warmIdle.
//
// database/sql has no minimum-idle setting: it opens a connection when a
// caller finds none idle, and that caller waits for the dial (TLS and auth,
// through PgBouncer) — measured in prod as 85-336ms db.connect spans on chat
// opens, whose snapshot fans out to ~10 concurrent reads at once. Connections
// leave the idle set all the time without anyone asking for fewer:
// ConnMaxLifetime retires them, a burst past MaxIdleConns closes the excess,
// and a fresh process starts with none. So this tops the idle set back up,
// off the request path, by checking out connections — the pool hands back its
// idle ones first and dials the rest — and returning them, which leaves them
// idle (n is at most MaxIdleConns). It never takes a connection a request
// could need: it asks only for what fits beside the ones in use.
func keepIdleWarm(db *sql.DB, n int, every time.Duration) {
	if n <= 0 {
		return
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		if !warmIdle(db, n) {
			return // closed
		}
		<-ticker.C
	}
}

// warmIdle tops db up to n idle connections, best-effort. It reports false
// once db is closed.
func warmIdle(db *sql.DB, n int) bool {
	st := db.Stats()
	if st.Idle >= n {
		return true
	}
	want := n
	if st.MaxOpenConnections > 0 && st.InUse+want > st.MaxOpenConnections {
		want = st.MaxOpenConnections - st.InUse
	}
	if want <= st.Idle {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conns := make([]*sql.Conn, 0, want)
	defer func() {
		for _, c := range conns {
			_ = c.Close() // back to the pool, idle
		}
	}()
	for range want {
		c, err := db.Conn(ctx)
		if errors.Is(err, sql.ErrConnDone) || (err != nil && strings.Contains(err.Error(), "database is closed")) {
			return false
		}
		if err != nil {
			logging.Debug("could not warm a database connection", "error", err)
			return true
		}
		conns = append(conns, c)
	}
	return true
}
