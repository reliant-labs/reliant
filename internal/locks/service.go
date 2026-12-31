// Copyright (c) 2025 Reliant Labs
//
// Package locks takes the named Postgres locks that serialize writers across
// every API server and worker replica sharing the database:
//
//   - the org lock (LockUserOrgs, LockUserOrgsShared): transaction-scoped,
//     taken inside the caller's transaction, first, and held until it ends;
//   - the run-control lock (LockChatRunControl) and the provider-key lock
//     (LockProviderKey): transaction-scoped too, but each held by a detached
//     transaction of its own that writes nothing, and let go by the release
//     func they return (or when ctx ends).
//
// The lock SQL and keys of the first two live in internal/store next to the
// rows they protect (store.LockUserOrgs, store.LockChatRunControl); this
// package is the one handle the services that take them depend on. The
// session-level locks that elect one replica to run a sweep are dblock's.
package locks

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/store"
)

// Deps is what the lock service is built from.
type Deps struct {
	// forge:optional-dep
	Logger *slog.Logger
	// forge:optional-dep
	Config *config.Config

	// DB is the database the locks are taken in. Required.
	DB orm.Context
}

// service takes its locks in deps.DB.
//
//forge:contract
type service struct {
	deps Deps
}

// New builds the lock service from deps.
//
// forge:constructor
func New(deps Deps) (Service, error) {
	if deps.DB == nil {
		return nil, errors.New("locks: Deps.DB is required")
	}
	return &service{deps: deps}, nil
}

// NewFromORM is the lock service over db, for a caller that builds its
// collaborators from a database handle rather than the app graph (the
// packages built from an orm.Context, such as rowreads, and tests). A nil db
// yields a service whose every lock fails.
func NewFromORM(db orm.Context) Service {
	return &service{deps: Deps{DB: db}}
}

// LockUserOrgs takes userID's org lock for the rest of the surrounding
// transaction and re-checks each read (store.LockUserOrgs). Call it inside a
// transaction, before any row lock of it.
func (s *service) LockUserOrgs(ctx context.Context, userID string, reads ...store.OrgRead) error {
	return store.LockUserOrgs(ctx, s.deps.DB, userID, reads...)
}

// LockUserOrgsShared is LockUserOrgs in shared mode
// (store.LockUserOrgsShared): it excludes the backfill, the moves and every
// exclusive holder, but not another shared one.
func (s *service) LockUserOrgsShared(ctx context.Context, userID string, reads ...store.OrgRead) error {
	return store.LockUserOrgsShared(ctx, s.deps.DB, userID, reads...)
}

// LockChatRunControl takes the chat's run-control lock and returns the func
// that releases it. Release is idempotent. It is store.LockChatRunControl,
// which says why the lock exists and how it is held; inside a transaction it
// refuses with store.ErrRunControlInTx.
func (s *service) LockChatRunControl(ctx context.Context, chatID string) (func(), error) {
	if s.deps.DB == nil {
		return nil, errors.New("database connection not initialized")
	}
	return store.LockChatRunControl(ctx, s.deps.DB, chatID)
}

const providerKeyLockTimeout = "15s"

// LockProviderKey serializes credential replacement for one user's provider
// across every replica sharing this database, and returns the idempotent func
// that releases it.
//
// It is a transaction-scoped Postgres advisory lock held by a transaction that
// writes nothing: the caller's own reads and writes run on other connections.
// The lock is also released when ctx ends.
func (s *service) LockProviderKey(ctx context.Context, userID, provider string) (func(), error) {
	if s.deps.DB == nil {
		return nil, errors.New("database connection not initialized")
	}
	tx, err := s.deps.DB.BeginDetached(ctx, orm.ReadCommitted)
	if err != nil {
		return nil, fmt.Errorf("begin provider-key lock transaction: %w", err)
	}
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '`+providerKeyLockTimeout+`'`); err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("set provider-key lock timeout: %w", err)
	}
	name := fmt.Sprintf("provider-key:%d:%s:%s", len(userID), userID, provider)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, name); err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("acquire provider-key lock: %w", err)
	}
	var once sync.Once
	return func() { once.Do(func() { _ = tx.Rollback() }) }, nil
}
