// Copyright (c) 2025 Reliant Labs
package trigger

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
)

// A trigger that takes end users' runs and names a machine is not switched on:
// such a run has no machine.
func TestEndUserRunsAreNotSwitchedOnWithAMachine(t *testing.T) {
	t.Parallel()
	env := setupTriggerTest(t)
	now := time.Now().UTC()

	stored := func(config, daemonID string, noMachine bool) string {
		id := uuid.NewString()
		require.NoError(t, triggertest.Create(env.ctx, env.repo, &core.Trigger{
			ID: id, UserID: env.userID, ProjectID: env.projectID, Name: "react " + id,
			Kind: core.TriggerKindWorkflowEvent, Workflow: "builtin://agent", Message: "look at that run",
			DaemonID: daemonID, NoMachine: noMachine, Config: []byte(config), CreatedAt: now, UpdatedAt: now,
		}))
		return id
	}
	enable := func(id string) error {
		_, err := env.svc.SetTriggerEnabled(env.ctx, connect.NewRequest(&reliantv1.SetTriggerEnabledRequest{Id: id, Enabled: true}))
		return err
	}

	err := enable(stored(`{"end_user_runs": true}`, env.daemonID, false))
	require.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)
	assert.Contains(t, err.Error(), runevents.EndUserRunsHaveNoMachine)

	require.NoError(t, enable(stored(`{"end_user_runs": true}`, "", true)), "no machine")
	require.NoError(t, enable(stored(`{}`, env.daemonID, false)), "the owner's own runs only")
}
