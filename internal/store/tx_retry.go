// Copyright (c) 2025 Reliant Labs
package store

import "github.com/reliant-labs/forge/pkg/orm"

// The retry classifiers reliant's transactions name at their call site, with
// orm.TxOptions.WithRetryOn. A transaction is re-run on 40001 / 40P01 (a lost
// serialization race or a deadlock) whatever its classifiers; these add the
// failures a given body knows to be retryable. A classifier counts only on
// the OUTERMOST transaction: a nested RunTx joins the one on ctx and ignores
// its policy, so a body whose inner write needs a classifier puts it on the
// transaction that encloses it.
//
// Both are pure: they read an error and touch no data, which is why the
// handler packages may name them (storeCallAllowlist in
// internal/architecture/store_scope_test.go).

// RetryTxAborted reports the failures that end a transaction a re-run can
// still commit: a deferred constraint failed at COMMIT (40002), a statement
// ran after an earlier one failed and its error was swallowed (25P02), or a
// COMMIT that postgres turned into a ROLLBACK for the same reason. It is the
// set the deleted db.Repo's retry ladder retried beyond 40001 / 40P01, less
// 23505, and every transaction that went through the repository names it, so
// the set survived the move to orm.Client.RunTx.
//
//	repo.RunTx(ctx, orm.Serializable.WithRetryOn(store.RetryTxAborted), fn)
func RetryTxAborted(err error) bool {
	return abortedStates(err) || orm.RetryOnCommitRollback(err)
}

// abortedStates is RetryTxAborted's SQLSTATE half, built once.
var abortedStates = orm.RetryOnSQLState("40002", "25P02")

// RetryRacedInsert reports a unique violation (23505), for a body that races
// another writer to an insert and finds the winner's row when it runs again:
// a message's seq allocation, which heals itself on the re-run, or two
// creates of one new thread id. Everywhere else 23505 is the answer
// AlreadyExists, and retrying it only delays that answer, so name it only
// where the body says why its insert races.
//
//	orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts).
//		WithRetryOn(store.RetryTxAborted).WithRetryOn(store.RetryRacedInsert)
func RetryRacedInsert(err error) bool {
	return uniqueViolation(err)
}

// uniqueViolation is RetryRacedInsert's SQLSTATE test, built once.
var uniqueViolation = orm.RetryOnSQLState("23505")
