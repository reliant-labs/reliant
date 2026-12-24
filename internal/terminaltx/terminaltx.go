// Copyright (c) 2026 Reliant Labs

// Package terminaltx runs the transaction that records how a run ended: its
// status and the cascade that ends its descendant workflows and their threads.
//
//forge:exclude-contract: one function over the caller's own transaction; no state and no second implementation
package terminaltx

import (
	"context"
	"errors"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/store"
)

// Tx is the repository's transaction.
type Tx interface {
	RunTx(ctx context.Context, policy orm.TxPolicy, fn func(ctx context.Context) error) error
}

// policy re-runs an attempt that lost a serialization race.
var policy = orm.Serializable.WithRetryOn(store.RetryTxAborted)

// Run runs fn, the terminal write of workflowID, in a SERIALIZABLE
// transaction (or in the one ctx carries).
//
// An attempt that loses a serialization race is rolled back and run again,
// which nobody has to act on: statuswrite logs it at DEBUG. One that is still
// conflicting after the last attempt was not recorded, and the run and its
// threads still read as live. Some callers retry that later and warn, so it is
// an ERROR here, once, for all of them.
func Run(ctx context.Context, tx Tx, workflowID string, fn func(ctx context.Context) error) error {
	err := tx.RunTx(ctx, policy, fn)
	if errors.Is(err, svcerr.ErrAborted) {
		logging.ErrorContext(ctx, "A run's end was not recorded: its transaction ran out of retries",
			"workflowID", workflowID, "error", err)
	}
	return err
}
