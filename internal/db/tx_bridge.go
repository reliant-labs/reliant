// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"database/sql"

	"github.com/reliant-labs/forge/pkg/orm"
)

// One transaction, one client.
//
// The Repository's queries are internal/store's (the forge ORM), on ONE pool,
// and share ONE notion of "the transaction ctx carries": forge's. Repo.RunTx
// is the embedded orm.Client's, so every generated delegate and _repo_ext.go
// query called with the ctx it hands f joins that transaction, and a RunTx
// inside another joins rather than begins. Whichever RunTx opens the
// transaction owns its retry policy: the policy it names, 40001/40P01 plus
// its WithRetryOn classifiers.

// WrappedDBTX holds the Repository's pool and the forge ORM client over it:
// DB(ctx) for a raw statement in whatever transaction ctx carries (tests), and
// the detached BeginTxWithOptions.
type WrappedDBTX struct {
	db *sql.DB
	// orm is the forge ORM client over db, the Repo's embedded client: the
	// transaction it carries in ctx is the one DB(ctx) resolves to.
	orm *orm.Client
}

// DB returns the executor for a statement run with ctx: the *sql.Tx of the
// transaction ctx carries on this pool, or the pool (orm.Client.SQLConn).
func (w *WrappedDBTX) DB(ctx context.Context) orm.SQLConn {
	return w.orm.SQLConn(ctx)
}
