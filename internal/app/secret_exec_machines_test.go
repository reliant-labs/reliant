// Copyright (c) 2026 Reliant Labs
package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/secretexec"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// prepareRouter answers exec.prepare with errs in order, repeating the last;
// a nil answers it.
type prepareRouter struct {
	toolexec.DaemonRouter
	errs  []error
	sends int
}

func (r *prepareRouter) SendDaemonCommandToDaemon(context.Context, string, string, string, []byte, int32) ([]byte, error) {
	err := r.errs[min(r.sends, len(r.errs)-1)]
	r.sends++
	if err != nil {
		return nil, err
	}
	return []byte(`{"head":"abc123"}`), nil
}

func shortenSecretExecWaits(t *testing.T) {
	t.Helper()
	budget, wait := secretExecRefusedBudget, secretExecRefusedWait
	secretExecRefusedBudget, secretExecRefusedWait = 50*time.Millisecond, time.Millisecond
	t.Cleanup(func() { secretExecRefusedBudget, secretExecRefusedWait = budget, wait })
}

// A machine finalizing a workspace's recovery refuses exec.prepare for a
// moment: the command is sent again, so an approved card is not wasted.
func TestSecretExecPrepareWaitsOutARecoveryFinalization(t *testing.T) {
	shortenSecretExecWaits(t)
	secretExecRefusedBudget = time.Minute
	refused := toolexec.DaemonReportedFailure(secretexec.CommandPrepare, toolexec.ErrRecoveryFinalizing.Error())
	router := &prepareRouter{errs: []error{refused, refused, nil}}
	resp, err := secretExecMachines{router: router}.Prepare(context.Background(), "owner", "daemon-1", secretexec.PrepareRequest{})
	require.NoError(t, err)
	require.Equal(t, "abc123", resp.Head)
	require.Equal(t, 3, router.sends)
}

// Each reason the machine did not inspect the command is named; only the
// momentary refusal is sent again.
func TestSecretExecPrepareSaysWhyItFailed(t *testing.T) {
	shortenSecretExecWaits(t)
	reported := func(text string) error { return toolexec.DaemonReportedFailure(secretexec.CommandPrepare, text) }
	unknown := errors.New("nats: internal detail")
	for _, tc := range []struct {
		name    string
		err     error
		want    string
		resends bool
	}{
		{"finalizing", reported(toolexec.ErrRecoveryFinalizing.Error()), "the machine is cleaning up a workspace", true},
		{"timed out", toolexec.ErrDaemonTimeout, "the machine could not inspect the command: the machine did not answer in time; nothing ran", false},
		{"daemon's words", reported("working directory does not exist: /gone"), "the machine could not inspect the command: working directory does not exist: /gone; nothing ran", false},
		{"unknown", unknown, "run_with_secrets could not prepare the command (logged server-side); nothing ran", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := &prepareRouter{errs: []error{tc.err}}
			_, err := secretExecMachines{router: router}.Prepare(context.Background(), "owner", "daemon-1", secretexec.PrepareRequest{})
			require.ErrorIs(t, err, tc.err)
			require.Contains(t, tools.SecretUseRefusalLine(err), tc.want)
			require.Equal(t, tc.resends, router.sends > 1)
		})
	}
}
