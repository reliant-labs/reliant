// Copyright (c) 2026 Reliant Labs
package rowreads

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
)

// The checkout teardown rows (reliant#2429): a remove or reclone of a
// project's checkout on a machine, recorded before the command is sent and
// settled from what the machine acknowledges. They ride with the worktree
// rows because a pending one holds back CreateWorktree on that checkout.

// BeginCheckoutTeardown records a teardown of the project's checkout on the
// machine, before the command is sent, and returns it. A pending teardown of
// the same kind and path is a retry: it is returned as is, so the retry sends
// the same operation id and the machine runs it at most once. A pending one of
// another kind or path is a db.CheckoutTeardownBusyError. A returned retry has
// Reused set: whether the first delivery ran, and on which kind of daemon, is
// unknown, so the caller asks the machine (checkoutteardown.Query) before
// sending anything.
//
// guard, when not nil, runs inside the transaction, under the exclusive side
// of the checkout lock a workspace insert takes shared (CreateWorktree), so its
// view of the workspaces (requireNoWorkspacesOn) holds until the row commits;
// from then on the row itself refuses new workspaces.
func (r Reads) BeginCheckoutTeardown(ctx context.Context, projectID, daemonID, kind, path string, guard func(ctx context.Context) error) (*db.CheckoutTeardown, error) {
	if r.conn == nil {
		return nil, ErrNoDatabase
	}
	if projectID == "" || daemonID == "" || path == "" {
		return nil, fmt.Errorf("project ID, daemon ID and path cannot be empty")
	}
	if kind != db.CheckoutTeardownRemove && kind != db.CheckoutTeardownReclone {
		return nil, fmt.Errorf("unknown checkout teardown kind %q", kind)
	}
	var op *db.CheckoutTeardown
	err := r.conn.RunTx(ctx, orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts), func(txCtx context.Context) error {
		op = nil
		if err := store.LockProjectCheckout(txCtx, r.conn, projectID, daemonID, false); err != nil {
			return err
		}
		pending, err := store.PendingCheckoutTeardown(txCtx, r.conn, projectID, daemonID, true)
		if err != nil {
			return err
		}
		if pending != nil {
			if pending.Kind != kind || pending.Path != path {
				return &db.CheckoutTeardownBusyError{Teardown: pending}
			}
			pending.Reused = true
			op = pending
			return nil
		}
		if guard != nil {
			if err := guard(txCtx); err != nil {
				return err
			}
		}
		now := time.Now().UTC()
		row := &db.CheckoutTeardown{
			ID: uuid.NewString(), ProjectID: projectID, DaemonID: daemonID,
			Kind: kind, Path: path, State: db.CheckoutTeardownPending,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := store.CreateCheckoutTeardown(txCtx, r.conn, row); err != nil {
			return fmt.Errorf("failed to record the checkout teardown: %w", err)
		}
		op = row
		return nil
	})
	if err != nil {
		return nil, err
	}
	return op, nil
}

// SettleCheckoutTeardown records the outcome of the pending teardown id and
// returns the row as it then is. A remove that is done drops the machine's
// project_daemons row (the checkout is gone) in the same transaction, unless
// the row has since moved to another path. Settling a settled teardown
// changes nothing, so the answers of a retry and a status query can both
// arrive.
func (r Reads) SettleCheckoutTeardown(ctx context.Context, id, state, detail string) (*db.CheckoutTeardown, error) {
	if r.conn == nil {
		return nil, ErrNoDatabase
	}
	switch state {
	case db.CheckoutTeardownDone, db.CheckoutTeardownFailed, db.CheckoutTeardownNotRun, db.CheckoutTeardownExpired:
	default:
		return nil, fmt.Errorf("cannot settle a checkout teardown as %q", state)
	}
	var out *db.CheckoutTeardown
	err := r.conn.RunTx(ctx, orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts), func(txCtx context.Context) error {
		row, err := store.LockCheckoutTeardown(txCtx, r.conn, id)
		if err != nil {
			return err
		}
		if row == nil {
			return svcerr.NotFound("checkout teardown")
		}
		out = row
		if row.State != db.CheckoutTeardownPending {
			return nil
		}
		now := time.Now().UTC()
		if err := store.SettleCheckoutTeardownRow(txCtx, r.conn, id, state, detail, now); err != nil {
			return err
		}
		row.State, row.Detail, row.UpdatedAt, row.SettledAt = state, detail, now, &now
		if state != db.CheckoutTeardownDone || row.Kind != db.CheckoutTeardownRemove {
			return nil
		}
		pd, err := store.GetProjectDaemonByPK(txCtx, r.conn, row.ProjectID, row.DaemonID)
		if errors.Is(err, orm.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if pd.Path != row.Path {
			return nil
		}
		return store.RemoveProjectDaemon(txCtx, r.conn, row.ProjectID, row.DaemonID)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
