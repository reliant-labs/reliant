package db

import (
	"fmt"

	"github.com/reliant-labs/reliant/internal/store"
)

// CheckoutTeardown is one remove or reclone of a project's checkout on a
// machine, by the operation id the machine acknowledges (reliant#2429). While
// one is pending, no branch workspace of that checkout is created.
type CheckoutTeardown = store.CheckoutTeardown

// Teardown kinds.
const (
	CheckoutTeardownRemove  = "remove"
	CheckoutTeardownReclone = "reclone"
)

// Teardown states.
const (
	CheckoutTeardownPending = store.CheckoutTeardownPending
	CheckoutTeardownDone    = store.CheckoutTeardownDone
	CheckoutTeardownFailed  = store.CheckoutTeardownFailed
	CheckoutTeardownNotRun  = store.CheckoutTeardownNotRun
	CheckoutTeardownExpired = store.CheckoutTeardownExpired
)

// CheckoutTeardownPendingError is rowreads.Reads.CreateWorktree refusing a branch workspace
// of a checkout whose teardown has not settled: the machine may still be
// deleting the repository the workspace would be a worktree of.
type CheckoutTeardownPendingError struct {
	Teardown *CheckoutTeardown
}

func (e *CheckoutTeardownPendingError) Error() string {
	return fmt.Sprintf("a %s of the project's checkout on this machine (operation %s) has not been confirmed finished",
		e.Teardown.Kind, e.Teardown.ID)
}

// CheckoutTeardownBusyError is rowreads.Reads.BeginCheckoutTeardown finding a different
// teardown of the checkout still pending: a remove while a reclone is
// unsettled, or one of another path.
type CheckoutTeardownBusyError struct {
	Teardown *CheckoutTeardown
}

func (e *CheckoutTeardownBusyError) Error() string {
	return fmt.Sprintf("a %s of the project's checkout on this machine (operation %s) has not finished",
		e.Teardown.Kind, e.Teardown.ID)
}
