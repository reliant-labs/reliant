// Copyright (c) 2026 Reliant Labs
package toolexec

import (
	"context"
	"errors"
)

type callMachineContextKey struct{}

// WithCallMachine names the machine a tool call was sent to, as the call's row
// records it, for a cancel or a move to the background sent from another
// process than the one running the call. The signal goes to that machine or,
// when it is not connected, nowhere (IsDaemonNotConnected): the user's other
// machines do not run the call. "" leaves the machine to be resolved.
func WithCallMachine(ctx context.Context, daemonID string) context.Context {
	if daemonID == "" {
		return ctx
	}
	return context.WithValue(ctx, callMachineContextKey{}, daemonID)
}

// CallMachineFromContext returns the machine named by WithCallMachine, or "".
func CallMachineFromContext(ctx context.Context) string {
	daemonID, _ := ctx.Value(callMachineContextKey{}).(string)
	return daemonID
}

// IsDaemonNotConnected reports whether err says that the machine a request was
// for is not connected, so that the request reached no machine.
func IsDaemonNotConnected(err error) bool {
	return errors.Is(err, errDaemonNotConnected)
}
