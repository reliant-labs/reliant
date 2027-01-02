// Copyright (c) 2026 Reliant Labs

// Package callmachine carries the machine a running tool call was sent to
// through a context, from the process that reads the call's row to the daemon
// router that signals the machine, and holds the reasons a user's stop gives.
// It is a package of its own because internal/threads sends such signals too,
// and internal/toolexec imports it.
//
//forge:exclude-contract: pure context marker carrying a daemon id through a context.Context; no I/O, state or time
package callmachine

import (
	"context"
	"errors"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/errreason"
)

type contextKey struct{}

// With names the machine a tool call was sent to, as the call's row
// records it, for a cancel or a move to the background sent from another
// process than the one running the call. The signal goes to that machine or,
// when it is not connected, nowhere (IsNotConnected): the user's other
// machines do not run the call. "" leaves the machine to be resolved.
func With(ctx context.Context, daemonID string) context.Context {
	if daemonID == "" {
		return ctx
	}
	return context.WithValue(ctx, contextKey{}, daemonID)
}

// FromContext returns the machine named by With, or "".
func FromContext(ctx context.Context) string {
	daemonID, _ := ctx.Value(contextKey{}).(string)
	return daemonID
}

// ErrNotConnected is the daemon router's error for a machine that is not
// connected. A USER error — the machine is closed or restarting — whose text
// carries daemonoffline.ErrorSubstring, the marker every surface keys on.
// Its reason is errreason.DaemonNotConnected.
var ErrNotConnected = svcerr.WithReason(svcerr.WithClass(svcerr.Unavailable("no daemon connected for user"), svcerr.ClassUser), errreason.DaemonNotConnected)

// IsNotConnected reports whether err says that the machine a request was
// for is not connected, so that the request reached no machine.
func IsNotConnected(err error) bool {
	return errors.Is(err, ErrNotConnected)
}

// The reasons of a stop the user asked for. Each goes to the machine with the
// cancel and onto the call's row as its error message. Servers of older
// releases send the same texts, so they must not change.
const (
	UserCancelledCall    = "user cancelled tool call"
	UserInterruptedAgent = "user interrupted the agent"
	UserPausedAgent      = "user paused the agent"
)

// ChatHeld is the reason of a stop because the call's chat is on hold
// (internal/chathold). Nobody asked for it, and it ends the command like a
// user's stop: what the chat is held for must not go on on a machine.
const ChatHeld = "the chat is on hold"

// UserStop reports whether reason is that of a stop that ends the command: one
// the user asked for, or a hold's (ChatHeld). Any other text, an empty or
// unknown one included, is not: a call is also cancelled by clean-ups, and by a
// wait that ended.
func UserStop(reason string) bool {
	switch reason {
	case UserCancelledCall, UserInterruptedAgent, UserPausedAgent, ChatHeld:
		return true
	}
	return false
}

// NotConnectedMessage is what a cancel says, in its answer and on the call's
// row, when the call's machine could not be told to stop the command. Only a
// user's stop writes it.
const NotConnectedMessage = "This call's machine is not connected, so the stop could not be delivered. The command may still be running there."
