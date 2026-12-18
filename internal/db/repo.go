// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/retry"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/observability"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/vault"
)

const (
	// Retry configuration.
	//
	// maxRetries is the retry count orm.Serializable's attempt budget
	// (orm.DefaultTxMaxAttempts == maxRetries+1, pinned by
	// repo_runtx_retry_test.go) was sized from; RunTx spends that budget.
	//
	// maxRetries is sized for the contention the product actually generates,
	// not for an idle database. Update sequences are allocated from ONE
	// counter row per user (update_stream_counters), so every concurrent chat
	// belonging to a user contends on that single row — and a user running
	// many chats at once is the normal case, not the edge case.
	//
	// Measured on the dev Postgres, 5 writes per writer, all on one counter:
	//
	//	writers   failure rate at maxRetries=3
	//	2         0%
	//	4         0%
	//	8         5%
	//	16        8.8%
	//
	// A failed allocation surfaces to the user as a lost update event, so this
	// was a real defect above ~8 concurrent chats and not merely a flaky test.
	// The same measurement shows the work always completes with a little more
	// headroom: at 32 writers every write succeeded within one additional
	// outer attempt. 6 retries (7 attempts) covers 32-way contention with
	// margin, and the ladder is capped by maxRetryDelay so the added budget
	// costs nothing when there is no conflict — a transaction that does not
	// conflict never sleeps at all.
	//
	// That budget was never enough on its own: under SERIALIZABLE every
	// commit on the counter row aborts each writer waiting behind it, so the
	// failure rate keeps climbing with fan-out whatever the budget is. User
	// update allocation has since moved off the serializable path
	// (CreateUserUpdate runs at READ COMMITTED), where a waiter takes the
	// next number instead of aborting. The budget still covers every other
	// SERIALIZABLE writer.
	maxRetries     = 6
	baseRetryDelay = 50 * time.Millisecond
	maxRetryDelay  = 1 * time.Second

	// Default timeout for database operations
	defaultDBTimeout = 10 * time.Second
)

// runAfterCommit defers callback until the transaction ctx carries commits.
// It is orm.AfterCommit: the callbacks belong to one transaction ATTEMPT, so
// a failed attempt's are discarded with it and only the attempt that commits
// runs its own — whichever layer opened the transaction.
func runAfterCommit(ctx context.Context, callback func()) error {
	if err := orm.AfterCommit(ctx, func(context.Context) { callback() }); err != nil {
		return errors.New("after-commit callback requires repository transaction")
	}
	return nil
}

// ============================================================================
// TRANSACTION HELPER TYPES
// ============================================================================

// txMetrics holds timing and retry data for transaction monitoring
type txMetrics struct {
	txStartTime  time.Time
	totalRetries int
}

// txResult represents the outcome of a transaction attempt
type txResult struct {
	committed      bool
	beginDuration  time.Duration
	execDuration   time.Duration
	commitDuration time.Duration
	err            error
}

// UserUpdateNotifier is called after a user update is persisted to the DB.
// Implementations broadcast the event to connected streams.
type UserUpdateNotifier func(update *UserUpdate)

// ChatUpdateNotifier is called after a chat update is persisted to the DB.
// Implementations broadcast the event to connected streams.
type ChatUpdateNotifier func(chatID string, seqNum int64, update ChatUpdate)

type Repo struct {
	DB     *WrappedDBTX
	driver DatabaseDriver

	// testVault is the throwaway credential vault a test Repo carries (EnableTestCredentialSealing),
	// so the credential packages a test builds over it seal and open. Nil in production, where
	// internal/app builds them over the booted vault.
	testVault vault.Service

	// session is the DatabaseConfig.DirectURL pool, for work that needs a
	// Postgres session to itself. Nil means DB already has session
	// semantics; see sessionPool.
	session *sql.DB

	// Update notifiers — set via SetUpdateNotifiers to push events to
	// streaming hubs after DB writes. Nil = no notification (tests, CLI).
	onUserUpdate UserUpdateNotifier
	onChatUpdate ChatUpdateNotifier

	// retrySleep waits out RunTx's backoff between attempts. Nil (always, in
	// production) means time.Sleep. A test sets it to record the backoff
	// ladder instead of sleeping through it: an exhausted retry budget is
	// ~2.5s of sleep. Per Repo, so parallel tests cannot see each other's.
	retrySleep func(time.Duration)
}

// backoffBeforeRetry sleeps calculateBackoff(attempt) before RunTx retries.
func (r *Repo) backoffBeforeRetry(attempt int) {
	delay := calculateBackoff(attempt)
	if r.retrySleep != nil {
		r.retrySleep(delay)
		return
	}
	time.Sleep(delay)
}

// NewRepo creates a new Repo with the given database
func NewRepo(db *sql.DB) (*Repo, error) {
	return NewRepoWithDriver(db, DriverPostgres)
}

// NewRepoWithDriver builds the Repository and the forge ORM client over the
// one pool db, sharing one transaction: see WrappedDBTX. It pings db (the ORM
// client's constructor does).
func NewRepoWithDriver(db *sql.DB, driver DatabaseDriver) (*Repo, error) {
	client, err := orm.NewClientWithDB(db, "postgres")
	if err != nil {
		return nil, fmt.Errorf("orm client: %w", err)
	}
	return &Repo{
		DB:     &WrappedDBTX{db: db, orm: client},
		driver: driver,
	}, nil
}

// ORM is the forge ORM client over the Repository's pool — the orm.Context
// internal/store's generated delegates and _repo_ext.go queries take. It
// shares the Repository's transaction in both directions (WrappedDBTX), so a
// store call inside RunTx and a Repository call inside ORM().RunTx each join
// the transaction the other opened.
func (r *Repo) ORM() *orm.Client {
	if r == nil || r.DB == nil {
		return nil
	}
	return r.DB.orm
}

// SetUpdateNotifiers configures callbacks that are invoked after successful
// DB writes to user_updates and chat_updates. This bridges the DB layer to
// the streaming hub without introducing a direct dependency on the streaming package.
func (r *Repo) SetUpdateNotifiers(onUser UserUpdateNotifier, onChat ChatUpdateNotifier) {
	r.onUserUpdate = onUser
	r.onChatUpdate = onChat
}

func NewRepoFromConfig(cfg DatabaseConfig) (*Repo, error) {
	db, err := ConnectWithConfig(cfg)
	if err != nil {
		return nil, err
	}

	repo, err := NewRepoWithDriver(db, cfg.Driver)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	if cfg.DirectURL != "" {
		session, err := openSessionPool(cfg.DirectURL)
		if err != nil {
			_ = db.Close()
			return nil, err
		}
		repo.WithSessionPool(session)
	}
	return repo, nil
}

// WithSessionPool routes session-scoped work (see DatabaseConfig.DirectURL) to
// pool instead of the main one. The Repo owns pool from here on: Close closes
// it.
func (r *Repo) WithSessionPool(pool *sql.DB) *Repo {
	r.session = pool
	return r
}

// sessionPool is where a caller that needs a Postgres session to itself takes
// its connection: the DirectURL pool when one is configured, else the main pool,
// which then has session semantics already.
func (r *Repo) sessionPool() *sql.DB {
	if r.session != nil {
		return r.session
	}
	return r.DB.SQLDB()
}

// Close closes the repository's pools. A connection the database end had
// already dropped is not a close failure: the main pool's connections do not
// report one (serverkit.OpenDB), and the session pool keeps no idle
// connection to close.
func (r *Repo) Close() error {
	err := r.DB.Close()
	if r.session != nil {
		err = errors.Join(err, r.session.Close())
	}
	return err
}

func (r *Repo) Ping(ctx context.Context) error {
	return r.DB.Ping(ctx)
}

// isRetryableError checks if an error is retryable (e.g., transaction conflicts)
func isRetryableError(err error) bool {
	if err == nil {
		return false
	}

	// Prefer classifying by SQLSTATE code when the pgx error is still in the
	// chain. This is robust against message-text variations (e.g. a 40001 can
	// be "could not serialize access ..." or "canceling statement due to
	// conflict with recovery" depending on where it was raised).
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "40001", // serialization_failure
			"40P01", // deadlock_detected
			"40002", // transaction_integrity_constraint_violation
			"25P02", // in_failed_sql_transaction (aborted tx; fresh BEGIN on retry)
			"23505": // unique_violation (parallel writers; see comment below)
			return true
		}
	}

	errMsg := strings.ToLower(err.Error())

	// Fallback for errors flattened to strings (e.g. re-wrapped with
	// errors.New) where the pgconn error is no longer in the chain.
	if strings.Contains(errMsg, "sqlstate 40001") ||
		strings.Contains(errMsg, "sqlstate 40p01") {
		return true
	}

	// Generic transaction/concurrency errors
	if strings.Contains(errMsg, "concurrent update") ||
		strings.Contains(errMsg, "could not serialize") ||
		strings.Contains(errMsg, "deadlock") ||
		strings.Contains(errMsg, "transaction conflict") {
		return true
	}

	// COMMIT of a transaction a statement had already aborted. The body
	// swallowed that statement's error — a best-effort read (render, health)
	// that logs and carries on — so the cause never reached this loop, and
	// under SERIALIZABLE it is almost always a 40001. Nothing was committed,
	// so a fresh attempt is safe; a cause that repeats every attempt just
	// exhausts the budget and fails as it would have.
	if errors.Is(err, pgx.ErrTxCommitRollback) ||
		strings.Contains(errMsg, "commit unexpectedly resulted in rollback") {
		return true
	}

	// Postgres: transaction already aborted by a prior failed statement (SQLSTATE 25P02).
	// Retrying the whole transaction from scratch will start a fresh BEGIN.
	if strings.Contains(errMsg, "25p02") ||
		strings.Contains(errMsg, "current transaction is aborted") {
		return true
	}

	// UNIQUE constraint violations during parallel operations
	// This handles the case where multiple parallel tool executions try to create
	// the same tool result message simultaneously. The constraint violation means
	// another transaction succeeded, so we should retry to find the created record.
	if strings.Contains(errMsg, "unique constraint") ||
		strings.Contains(errMsg, "constraint failed") {
		return true
	}

	return false
}

// txRetryBackoff is RunTx's wait ladder: baseRetryDelay doubling per retry,
// capped at maxRetryDelay, then ±25% jitter.
var txRetryBackoff = retry.Backoff{
	Initial: baseRetryDelay,
	Max:     maxRetryDelay,
	Jitter:  retry.ProportionalJitter(0.25),
}

// calculateBackoff returns the wait after the failed attempt (0-based):
// baseRetryDelay<<attempt, capped at maxRetryDelay, ±25%.
func calculateBackoff(attempt int) time.Duration {
	return txRetryBackoff.Delay(attempt + 1)
}

// GetPendingWrites returns 0 — write serialization has been removed (Postgres only).
func GetPendingWrites() int64 { return 0 }

// GetPeakPendingWrites returns 0 — write serialization has been removed (Postgres only).
func GetPeakPendingWrites() int64 { return 0 }

// ResetPeakPendingWrites is a no-op — write serialization has been removed (Postgres only).
func ResetPeakPendingWrites() {}

// ============================================================================
// TRANSACTION EXECUTION HELPERS
// ============================================================================

// executeTransaction executes a function within a transaction and handles commit/rollback.
// The returned txResult always has execDuration and commitDuration set; beginDuration
// should be set by the caller (attemptTransaction) since it tracks the BeginImmediate call.
func (r *Repo) executeTransaction(ctx context.Context, tx *orm.Tx, f func(ctx context.Context) error) txResult {
	var result txResult

	// Setup deferred rollback for panics and errors
	defer func() {
		if !result.committed {
			_ = tx.Rollback()
		}
	}()

	// Execute the transaction function under the ctx tx.RunTx hands it: a
	// forge transaction context, which this package's queries (WrappedDBTX)
	// and internal/store's both resolve to. After-commit callbacks
	// (runAfterCommit, orm.AfterCommit) belong to this attempt, so a
	// SERIALIZABLE retry cannot publish events created by the rolled-back
	// attempt.
	execTime := time.Now()
	err := tx.Join(ctx, f)
	result.execDuration = time.Since(execTime)

	if err != nil {
		result.err = err
		return result
	}

	// Commit, which runs the attempt's after-commit callbacks once it has.
	commitTime := time.Now()
	err = tx.Commit()
	result.commitDuration = time.Since(commitTime)

	if err != nil {
		observability.DBErrorsTotal.WithLabelValues("commit", string(r.driver)).Inc()
		result.err = err
		return result
	}

	result.committed = true
	return result
}

// logTransactionTiming logs slow or notable transaction timing
func logTransactionTiming(metrics *txMetrics, result *txResult) {
	totalDuration := time.Since(metrics.txStartTime)

	if totalDuration > 1*time.Second {
		logging.Warn("Slow transaction detected",
			"totalDuration", totalDuration,
			"begin", result.beginDuration,
			"exec", result.execDuration,
			"commit", result.commitDuration,
			"retries", metrics.totalRetries)
	} else if totalDuration > 100*time.Millisecond {
		logging.Debug("Transaction timing",
			"totalDuration", totalDuration,
			"begin", result.beginDuration,
			"exec", result.execDuration,
			"commit", result.commitDuration,
			"retries", metrics.totalRetries)
	}
}

// RunTx runs f in a transaction at policy — an orm level (orm.Serializable,
// orm.ReadCommitted, orm.RepeatableRead) or an orm.TxOptions refined from one
// (orm.ReadCommitted.WithMaxAttempts(n), orm.Serializable.WithReadOnly()).
// There is no default: SERIALIZABLE and READ COMMITTED make opposite
// correctness arguments (the database proves serializability, versus a lock
// or a single statement does), so a level is the caller's decision, spelled
// at the call site. A blank one is refused (orm.ErrInvalidTxOptions) naming
// that site. internal/db/SCHEMA.md rule 7 says how to choose.
//
// The policy's attempt budget bounds how many times f runs; this
// Repository's own ladder (isRetryableError: 40001 and 40P01 as pkg/orm
// retries, plus 23505, 25P02 and 40002) decides which failures spend it, with
// calculateBackoff between attempts. orm.Serializable carries 7 attempts and
// orm.ReadCommitted 1, so a lock-based READ COMMITTED transaction is not
// re-run unless its caller asks with WithMaxAttempts(n). A failure that is not
// retryable, or the last attempt's, is returned verbatim; with one attempt
// (WithMaxAttempts(1)) the raw conflict reaches the caller unabsorbed, which
// is what a contention measurement wants.
//
// Inside a transaction ctx already carries, f joins it and the policy (still
// validated) is ignored: the ambient transaction's mode cannot change
// mid-flight. That is safe in the direction that matters — a read-only inner
// call joining a read-write transaction just reads — and the reverse, a write
// joining a read-only transaction, is rejected by Postgres at the write,
// which is exactly where the mistake is.
//
//forge:tx-opener level-arg=1
func (r *Repo) RunTx(ctx context.Context, policy orm.TxPolicy, f func(ctx context.Context) error) error {
	opts, err := orm.ResolveTxPolicy("Repo.RunTx", policy)
	if err != nil {
		return err
	}
	if r.DB == nil {
		observability.DBErrorsTotal.WithLabelValues("transaction", string(r.driver)).Inc()
		return errors.New("database connection not initialized")
	}

	// Already inside a transaction: join it rather than opening a nested one.
	if r.DB.inTx(ctx) {
		return f(ctx)
	}

	metrics := &txMetrics{txStartTime: time.Now()}
	err = r.runTxWithRetries(ctx, opts, f, metrics)
	duration := time.Since(metrics.txStartTime).Seconds()
	observability.DBQueryDuration.WithLabelValues("transaction", string(r.driver)).Observe(duration)
	return err
}

// RunTxReadOnly runs f in a SERIALIZABLE READ ONLY DEFERRABLE transaction:
// RunTx(ctx, orm.Serializable.WithReadOnly(), f), as orm.Client.RunTxReadOnly
// is. It takes no level because a read-only transaction has one right answer:
// Postgres rejects every write in it, so the lost update the level choice
// guards against cannot happen.
//
// This is a scalability lever, not a safety annotation. A SERIALIZABLE read
// takes PREDICATE LOCKS over whatever it touched — and a read that cannot use
// an index takes one over the whole relation. Those locks are what make two
// transactions on completely disjoint chats abort each other with SQLSTATE
// 40001. A READ ONLY DEFERRABLE transaction takes NO predicate locks and can
// never be aborted with a serialization failure: it waits at BEGIN until it
// can obtain a snapshot guaranteed free of later conflicts, and from then on
// runs without contributing to — or suffering from — the serialization graph.
// With one user running a dozen agents against one chat, measured contention
// was 81 serialization failures in ~50 minutes (12 of which exhausted the
// retry budget and reached the user), so removing read paths from the graph
// is the highest-leverage change available short of a schema redesign.
//
// The cost is the DEFERRABLE wait: on a busy database BEGIN can block
// briefly. That is the right trade for a read (it delays one query) and the
// wrong one for anything that writes — Postgres rejects writes in a read-only
// transaction outright, so a mislabelled path fails loudly rather than
// silently corrupting.
func (r *Repo) RunTxReadOnly(ctx context.Context, f func(ctx context.Context) error) error {
	return r.RunTx(ctx, orm.Serializable.WithReadOnly(), f)
}

// attemptFailure is the error one attemptTransaction ended with: BEGIN's, or
// the transaction's own when it did not commit. nil when it committed.
func attemptFailure(beginErr error, result *txResult) error {
	if beginErr != nil {
		return beginErr
	}
	if result.committed {
		return nil
	}
	return result.err
}

// runTxWithRetries runs the transaction up to opts.MaxAttempts times, while
// it fails with an error isRetryableError accepts. When the caller's context
// has ended it stops at once and logs nothing above DEBUG: the failure is the
// cancellation, and the caller reports it.
func (r *Repo) runTxWithRetries(ctx context.Context, opts orm.TxOptions, f func(ctx context.Context) error, metrics *txMetrics) error {
	// Each attempt is one forge transaction; this loop owns the retries.
	attemptOpts := opts.WithMaxAttempts(1)
	retries := opts.MaxAttempts - 1
	var lastErr error

	for attempt := 0; attempt <= retries; attempt++ {
		result, err := r.attemptTransaction(ctx, attemptOpts, f, metrics)
		if failure := attemptFailure(err, result); failure != nil && ctx.Err() != nil {
			// The caller's context ended — an activity's start-to-close
			// timeout, a request's deadline, a cancel — so BEGIN, or a
			// statement inside, failed for that reason and not for anything
			// the database did. Retrying is pointless and an ERROR here
			// pins the failure on the DB: during the 2026-10-23 worker CPU
			// stall every starved activity logged "Failed to begin
			// transaction" while Postgres was idle. The caller reports it,
			// once, with what it was doing (the activity wrapper: one WARN).
			logging.DebugContext(ctx, "Transaction abandoned: the caller's context ended",
				"error", failure,
				"ctxErr", ctx.Err(),
				"attempts", attempt+1,
				"duration", time.Since(metrics.txStartTime))
			return failure
		}
		if err != nil {
			// Begin transaction failed
			if isRetryableError(err) && attempt < retries {
				metrics.totalRetries++
				logging.DebugContext(ctx, "Transaction begin failed, retrying",
					"attempt", attempt+1,
					"maxRetries", retries,
					"error", err)
				r.backoffBeforeRetry(attempt)
				continue
			}
			logging.ErrorContext(ctx, "Failed to begin transaction", "error", err, "attempts", attempt+1)
			return err
		}

		if result.committed {
			logTransactionTiming(metrics, result)
			return nil
		}

		// Transaction failed - check if retryable
		if isRetryableError(result.err) && attempt < retries {
			metrics.totalRetries++
			lastErr = result.err
			logging.DebugContext(ctx, "Transaction failed, retrying",
				"attempt", attempt+1,
				"maxRetries", retries,
				"error", result.err)
			r.backoffBeforeRetry(attempt)
			continue
		}

		// Non-retryable business errors (e.g. a not-found from a lookup
		// inside the tx, or a TxOutcome such as a declined launch) are
		// expected control flow for callers — log them quietly so genuine
		// transaction failures stand out.
		if isExpectedTxOutcome(result.err) {
			logging.DebugContext(ctx, "Transaction returned business error (not retryable)",
				"error", result.err,
				"attempts", attempt+1,
				"duration", time.Since(metrics.txStartTime))
		} else {
			logging.ErrorContext(ctx, "Transaction failed",
				"error", result.err,
				"attempts", attempt+1,
				"duration", time.Since(metrics.txStartTime))
		}
		return result.err
	}

	// All retries exhausted
	logging.ErrorContext(ctx, "Transaction failed after all retries",
		"retries", metrics.totalRetries,
		"lastError", lastErr,
		"duration", time.Since(metrics.txStartTime))
	observability.DBErrorsTotal.WithLabelValues("transaction", string(r.driver)).Inc()

	if lastErr != nil {
		return errors.New("transaction failed after retries: " + lastErr.Error())
	}
	return errors.New("transaction failed after retries")
}

// TxOutcome marks an error a RunTx body returns to roll its transaction back ON
// PURPOSE: a decision the caller acts on, not a failure. launch.DeclinedError
// is one — a trigger waiting for workflow capacity declines its launch every
// poll until a slot frees. RunTx logs such an error at DEBUG instead of ERROR
// (an ERROR here becomes an issue in the error tracker, and the caller, which
// owns the decision, reports it however it should be reported).
type TxOutcome interface {
	error
	TxOutcome()
}

// isExpectedTxOutcome reports whether a RunTx body's error is expected
// control flow rather than a transaction failure.
func isExpectedTxOutcome(err error) bool {
	if svcerr.IsNotFound(err) || errors.Is(err, orm.ErrNoRows) {
		return true
	}
	var outcome TxOutcome
	return errors.As(err, &outcome)
}

// attemptTransaction tries to begin and execute a single transaction
// Returns (result, nil) if transaction was started, (nil, err) if begin failed
func (r *Repo) attemptTransaction(ctx context.Context, opts orm.TxOptions, f func(ctx context.Context) error, metrics *txMetrics) (*txResult, error) {
	beginTime := time.Now()
	tx, err := r.DB.beginSharedTx(ctx, opts)
	if err != nil {
		return nil, err
	}

	result := r.executeTransaction(ctx, tx, f)
	result.beginDuration = time.Since(beginTime)
	return &result, nil
}

// BeginTxWithOptions starts a DETACHED transaction on the pool, at policy:
// one the caller holds and ends itself, never carried in a ctx, so nothing
// else joins it (the provider-key lock). RunTx's transactions are
// beginSharedTx's. The caller owns it, so policy must be one attempt
// (orm.ReadCommitted, or orm.Serializable.WithMaxAttempts(1)); like RunTx it
// has no default level.
//
// database/sql's ReadOnly maps to Postgres READ ONLY. Combined with
// SERIALIZABLE it is also made DEFERRABLE: the transaction takes no predicate
// locks and cannot fail with a serialization error (see Repo.RunTxReadOnly).
//
//forge:tx-opener level-arg=1
func (w *WrappedDBTX) BeginTxWithOptions(ctx context.Context, policy orm.TxPolicy) (*sql.Tx, error) {
	opts, err := orm.ResolveDetachedTxPolicy("WrappedDBTX.BeginTxWithOptions", policy)
	if err != nil {
		return nil, err
	}
	level := sql.LevelSerializable
	switch opts.Isolation {
	case orm.ReadCommitted:
		level = sql.LevelReadCommitted
	case orm.RepeatableRead:
		level = sql.LevelRepeatableRead
	}
	tx, err := w.db.BeginTx(ctx, &sql.TxOptions{Isolation: level, ReadOnly: opts.ReadOnly})
	if err != nil {
		return nil, err
	}

	// DEFERRABLE only has meaning for a SERIALIZABLE READ ONLY transaction —
	// it is what buys the "no predicate locks, cannot be aborted" guarantee.
	// It is a no-op under READ COMMITTED (which already takes none), so it is
	// applied only where it does something.
	if opts.ReadOnly && opts.Isolation == orm.Serializable {
		// database/sql has no DEFERRABLE flag. Without it the transaction is
		// READ ONLY but still participates in the serialization graph — it can
		// still be aborted with 40001, which is the entire thing we are trying
		// to avoid. Set it explicitly on the open transaction.
		if _, err := tx.ExecContext(ctx, "SET TRANSACTION READ ONLY DEFERRABLE"); err != nil {
			tx.Rollback()
			return nil, fmt.Errorf("set read-only deferrable: %w", err)
		}
	}
	return tx, nil
}

// SQLDB exposes the underlying pool for stores that own their SQL rather than
// going through the Repository (see internal/connectorgrant). It
// deliberately ignores any ambient transaction: callers of this are
// self-contained stores, not participants in a caller's transaction.
func (w *WrappedDBTX) SQLDB() *sql.DB {
	return w.db
}

func (w *WrappedDBTX) Close() error {
	return w.db.Close()
}

func (w *WrappedDBTX) Ping(ctx context.Context) error {
	return w.db.PingContext(ctx)
}

// ==================== Sequence-based Sync for WebSocket ====================

// CreateChatUpdate creates a new chat update (for dual-write pattern)
// This operation is atomic - the sequence number generation and insert happen in a transaction
// to prevent race conditions when multiple parallel operations try to create updates.
//
// It runs at READ COMMITTED for the reason CreateUserUpdate does: every update
// for a chat is allocated from ONE counter row, and every thread, tool call and
// sub-agent of the chat writes through it. Under SERIALIZABLE each commit on
// that row aborts every writer waiting behind it with SQLSTATE 40001 ("could
// not serialize access due to concurrent update"); prod's reliant-pg logged
// thousands a day from this statement. At READ COMMITTED a waiter takes the
// next number in its one transaction, the row lock still keeps sequence order
// equal to commit order, and the insert reads nothing but the value the upsert
// returned. A call that joins an outer transaction inherits its isolation.
func (r *Repo) CreateChatUpdate(ctx context.Context, chatID string, updateType reliantv1.ChatUpdateType, entityID string, data string) error {
	// The allocation and the insert share one transaction: the counter's row
	// lock is what keeps sequence order equal to commit order, and a rollback
	// must take both back (store.AllocateUpdateSequence).
	return r.RunTx(ctx, orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts), func(ctx context.Context) error {
		chatUpdate, err := store.AppendChatUpdate(ctx, r.ORM(), chatID, updateType, entityID, data)
		if err != nil {
			return err
		}
		if r.onChatUpdate != nil {
			return runAfterCommit(ctx, func() {
				r.onChatUpdate(chatID, chatUpdate.SequenceNumber, chatUpdate)
			})
		}
		return nil
	})
}

// ==================== Approval Methods ==
// Note: Old tool_approvals and workflow_approvals have been consolidated into approvals table
// Methods now in repository_impl.go using the new unified Approval model

// =============================================================================
// Workflow Status Query Functions
// =============================================================================

// Workflow execution methods removed - use Temporal client directly to query workflow state
// Temporal is the source of truth for workflow execution status

// IsChatBusy removed - use Temporal client to query running workflows for a chat

// =============================================================================
// User Updates (Global WebSocket for workspace-level updates)
// =============================================================================

// CreateUserUpdate creates a new user update for the global WebSocket.
//
// Sequence allocation and the ledger insert are atomic in one transaction, and
// a call made inside a caller's transaction joins it.
//
// # Why READ COMMITTED
//
// Every update for a user is allocated from ONE counter row, so every chat that
// user has running contends on it — a multi-spawn run is dozens of writers on
// a single row. Under SERIALIZABLE (orm.Serializable) a writer that WAITS on
// that row lock is aborted with SQLSTATE 40001 the moment the holder commits:
// Postgres will not let a serializable transaction update a row version that
// changed after its snapshot. So each commit on the row aborts everyone queued
// behind it, and under real fan-out writers burned the whole retry budget and
// the update event was lost ("could not serialize access due to concurrent
// update"). Raising maxRetries only moved the threshold.
//
// At READ COMMITTED the same waiter re-evaluates against the committed row
// (EvalPlanQual) and takes N+1. The row lock is still held until COMMIT, so
// sequence order cannot diverge from commit order and the client's `WHERE
// sequence_number > cursor` resume contract holds exactly. This is the same
// reasoning, for the same shape of write, as SaveMessageAtomic's counters.
//
// What READ COMMITTED gives up is cross-statement stability. The two
// statements here do not need it: the insert uses only the value the upsert
// RETURNED, and reads nothing else.
//
// This only governs a transaction CreateUserUpdate opens itself. A call that
// joins an outer transaction (ctx already carries one) inherits that
// transaction's isolation — see RunTx — so the workflow-status
// writers that emit activity inside their own SERIALIZABLE RunTx still allocate
// serializably, and still rely on the outer retry ladder.
func (r *Repo) CreateUserUpdate(ctx context.Context, update *UserUpdate) error {
	// Whether the caller supplied an explicit ID. When they didn't, derive the
	// ID again on every transaction retry because the scoped allocation from a
	// failed attempt rolls back and the retried attempt obtains the then-current
	// next value.
	callerSuppliedID := update.ID != ""
	return r.RunTx(ctx, orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts), func(txCtx context.Context) error {
		if err := store.AppendUserUpdate(txCtx, r.ORM(), update, callerSuppliedID); err != nil {
			if chatDeletedUnder(err) {
				// Not a transaction failure: the caller decides (see
				// chatDeletedUnder).
				return chatGoneError{err}
			}
			return err
		}
		if r.onUserUpdate != nil {
			committedUpdate := *update
			return runAfterCommit(txCtx, func() {
				r.onUserUpdate(&committedUpdate)
			})
		}
		return nil
	})
}

// ChatMove is a chat's move to another project (chatwrite.Service.MoveChatToProject).
type ChatMove = store.ChatMove

// ============================================================================
// Node Execution Event Methods
// ============================================================================
// These methods emit real-time execution state to the chat_updates table for UI streaming

// EmitNodeExecutionEvent creates a node_execution update in chat_updates
// This is called when a workflow node starts, makes progress, or completes
func (r *Repo) EmitNodeExecutionEvent(ctx context.Context, eventType string, state *NodeExecutionState) error {
	if state == nil {
		return fmt.Errorf("node execution state is nil")
	}

	// Build the event data structure
	eventData := map[string]interface{}{
		"update_type": "node_execution",
		"event_type":  eventType, // "started", "progress", "completed", "failed"
		"node_id":     state.NodeID,
		"node_type":   state.NodeType,
		"status":      state.Status,
		"workflow_id": state.WorkflowID,
		"chat_id":     state.ChatID,
	}

	// Add optional fields if present
	if state.ParentNodeID != nil {
		eventData["parent_node_id"] = *state.ParentNodeID
	}
	if state.ActivityID != nil {
		eventData["activity_id"] = *state.ActivityID
	}
	if state.StartedAt != nil {
		eventData["started_at"] = state.StartedAt.UnixMilli()
	}
	if state.CompletedAt != nil {
		eventData["completed_at"] = state.CompletedAt.UnixMilli()
	}
	if state.DurationMs != nil {
		eventData["duration_ms"] = *state.DurationMs
	}
	if state.ExitCode != nil {
		eventData["exit_code"] = *state.ExitCode
	}
	if state.ErrorMessage != nil {
		eventData["error_message"] = *state.ErrorMessage
	}
	if state.Iteration != nil {
		eventData["iteration"] = *state.Iteration
	}
	if state.MaxIterations != nil {
		eventData["max_iterations"] = *state.MaxIterations
	}
	if len(state.Metadata) > 0 {
		eventData["metadata"] = state.Metadata
	}

	// Serialize to JSON
	eventJSON, err := json.Marshal(eventData)
	if err != nil {
		return fmt.Errorf("failed to marshal node execution event: %w", err)
	}

	// Use node_id as entity_id for deduplication and filtering
	entityID := fmt.Sprintf("%s:%s", state.WorkflowID, state.NodeID)

	return r.CreateChatUpdate(ctx, state.ChatID, UpdateTypeNodeExecution, entityID, string(eventJSON))
}
