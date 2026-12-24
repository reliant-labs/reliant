// Copyright (c) 2026 Reliant Labs
package toolexec

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/groupworkspace"
)

// Only the daemon's own answer says something about a group chat's folder: a
// refusal for the moment, and every way of getting no answer, do not.
func TestGroupWorkspaceUnanswered(t *testing.T) {
	t.Parallel()
	cmd := groupworkspace.EnsureCommand
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"no error":              {nil, false},
		"finalizing a recovery": {DaemonReportedFailure(cmd, ErrRecoveryFinalizing.Error()), true},
		"request timed out":     {daemonRequestError(cmd, nats.ErrTimeout), true},
		"caller's deadline":     {fmt.Errorf("%s: %w: %w", cmd, ErrDaemonTimeout, context.DeadlineExceeded), true},
		"not connected":         {daemonRequestError(cmd, nats.ErrNoResponders), true},
		"interrupted":           {fmt.Errorf("%s: %w", cmd, ErrDaemonConnectionInterrupted), true},
		"reconnecting":          {notDispatched(ErrDaemonReconnecting, "m"), true},
		"updating":              {ErrDaemonUpdating, true},
		"asleep":                {ErrDaemonSuspended, true},
		"gateway failed":        {errors.New(`daemon command failed: daemon gateway overloaded`), true},
		"older daemon":          {DaemonReportedFailure(cmd, "this machine is running an older version of Reliant"), false},
		"the daemon's failure":  {DaemonReportedFailure(cmd, "creating /home/u/.reliant: permission denied"), false},
		"unreadable answer":     {fmt.Errorf("%w: unreadable answer", errDaemonReportedFailure), false},
		"no machine":            {noMachine("none registered"), false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, GroupWorkspaceUnanswered(tc.err))
		})
	}
}
