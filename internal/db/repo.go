// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/vault"
)

// Repo is the Repository: the forge ORM client over the database pool, plus
// the session pool, the update publisher and a test's credential vault.
//
// It embeds the client, so a Repo IS an orm.Context: RunTx, RunTxReadOnly,
// RunTransaction and BeginDetached are forge's (pkg/orm), with forge's retry
// loop — 40001/40P01 plus whatever each call site's policy adds with
// WithRetryOn (store.RetryTxAborted, store.RetryRacedInsert) — and forge's
// error at exhaustion, svcerr.Aborted with the driver error as its cause. The
// DB field shadows the client's DB(), and Close and Ping are the Repo's own
// (they close the session pool too).
type Repo struct {
	*orm.Client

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

	// publisher is where the update streams the tests' constructors build
	// over this repository publish (SetUpdatePublisher). Production never
	// sets it: it hands the services the hubs itself. Nil publishes nothing.
	publisher core.UpdatePublisher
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
		Client: client,
		DB:     &WrappedDBTX{db: db, orm: client},
		driver: driver,
	}, nil
}

// ORM is the forge ORM client over the Repository's pool — the orm.Context
// internal/store's generated delegates and _repo_ext.go queries take, and the
// one the Repo embeds: r.RunTx is r.ORM().RunTx.
func (r *Repo) ORM() *orm.Client {
	if r == nil {
		return nil
	}
	return r.Client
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

// GetPendingWrites returns 0 — write serialization has been removed (Postgres only).
func GetPendingWrites() int64 { return 0 }

// GetPeakPendingWrites returns 0 — write serialization has been removed (Postgres only).
func GetPeakPendingWrites() int64 { return 0 }

// ResetPeakPendingWrites is a no-op — write serialization has been removed (Postgres only).
func ResetPeakPendingWrites() {}

// BeginTxWithOptions starts a DETACHED transaction on the pool, at policy:
// one the caller holds and ends itself, never carried in a ctx, so nothing
// else joins it (the provider-key lock). The caller owns it, so policy must be one attempt
// (orm.ReadCommitted, or orm.Serializable.WithMaxAttempts(1)); like RunTx it
// has no default level.
//
// database/sql's ReadOnly maps to Postgres READ ONLY. Combined with
// SERIALIZABLE it is also made DEFERRABLE: the transaction takes no predicate
// locks and cannot fail with a serialization error (see orm.Client.RunTxReadOnly).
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

// ==================== Approval Methods ==
// Note: Old tool_approvals and workflow_approvals have been consolidated into approvals table
// Methods now in repository_impl.go using the new unified Approval model

// =============================================================================
// Workflow Status Query Functions
// =============================================================================

// Workflow execution methods removed - use Temporal client directly to query workflow state
// Temporal is the source of truth for workflow execution status

// IsChatBusy removed - use Temporal client to query running workflows for a chat

// ChatMove is a chat's move to another project (chatwrite.Service.MoveChatToProject).
type ChatMove = store.ChatMove
