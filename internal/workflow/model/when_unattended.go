// Copyright (c) 2025 Reliant Labs
package model

import (
	"fmt"
	"strings"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// when_unattended is what a human gate (an approval, a waiting ask_question)
// does in an unattended run, one an automation started.
const (
	// WhenUnattendedResolve, the default, completes the gate at once without
	// asking anyone: nobody is watching the run.
	WhenUnattendedResolve = "resolve"
	// WhenUnattendedWait asks the run's owner (the automation's owner) in
	// their Inbox and waits for them, up to the gate's required timeout.
	WhenUnattendedWait = "wait"
)

// MaxUnattendedWait is the longest timeout a gate that waits in an
// unattended run may declare. The run holds its workflow's max_running slot
// (and its machine's workspace) while it waits, so the wait must end; a week
// covers a weekend and a holiday. Validation refuses a literal one above it;
// the runtime caps one written as an expression.
const MaxUnattendedWait = 7 * 24 * time.Hour

// WaitsWhenUnattended reports whether a when_unattended value opts the gate
// into waiting. Anything but "wait" (empty, "resolve", a typo the validator
// would refuse) is today's behaviour: resolve at once.
func WaitsWhenUnattended(v string) bool {
	return strings.TrimSpace(v) == WhenUnattendedWait
}

// HumanGateWhenUnattended returns an approval or ask_question node's
// when_unattended arg and its timeout arg, or nils for any other node.
func HumanGateWhenUnattended(n *reliantv1.Node) (whenUnattended, timeout *reliantv1.CelString) {
	if a := GetApprovalArgs(n); a != nil {
		return a.GetWhenUnattended(), a.GetTimeout()
	}
	if a := GetAskQuestionArgs(n); a != nil {
		return a.GetWhenUnattended(), a.GetTimeout()
	}
	return nil, nil
}

// UnattendedWaitTimeoutError reports why timeout cannot bound a gate that
// waits in an unattended run, or nil when it can.
func UnattendedWaitTimeoutError(timeout time.Duration) error {
	switch {
	case timeout <= 0:
		return fmt.Errorf("a gate that waits in an unattended run needs a positive timeout, not %s", timeout)
	case timeout > MaxUnattendedWait:
		return fmt.Errorf("a gate that waits in an unattended run may wait at most 168h (7 days), not %s", timeout)
	}
	return nil
}
