package trigger

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/stretchr/testify/require"
)

// One turn's pause_trigger calls run at once. They must not refuse each
// other: each pauses its own activation, and every one is recorded.
func TestAgentActivationConcurrentPausesAllApply(t *testing.T) {
	testkit.Slow(t, "DB-backed concurrent activation changes")
	env := setupTriggerTest(t)
	env.saveWorkflow(t, "triage", declaringWorkflowYAML)
	env.setApprovalMode(t, nil, automationpolicy.ApprovalNever)
	machine := env.daemonID
	message := "Run nightly checks"
	const n = 4
	ids := make([]string, n)
	for i := range ids {
		workflow := fmt.Sprintf("triage-%d", i)
		env.saveWorkflow(t, workflow, declaringWorkflowYAML)
		create := tools.ActivationParams{Name: fmt.Sprintf("nightly-%d", i), Workflow: workflow, WorkflowTrigger: "nightly", ProjectID: env.projectID, MachineID: &machine, Message: &message}
		created, err := env.svc.ManageActivation(env.ctx, env.userID, tools.ToolCreateTriggerActivation, create, "")
		require.NoError(t, err)
		ids[i] = created.ID
	}

	var wg sync.WaitGroup
	errs := make([]error, n)
	for i, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = env.svc.ManageActivation(env.ctx, env.userID, tools.ToolPauseTrigger, tools.ActivationParams{TriggerID: id}, "")
		}()
	}
	wg.Wait()
	for i, err := range errs {
		require.NoError(t, err, "pause %d", i)
	}
	for _, id := range ids {
		stored, err := store.GetTrigger(env.ctx, env.repo.ORM(), id)
		require.NoError(t, err)
		require.False(t, stored.Enabled)
		history, err := store.TriggerChanges(env.ctx, env.repo.ORM(), env.userID, id)
		require.NoError(t, err)
		require.Equal(t, "pause", history[0].Operation)
		require.Equal(t, "auto:pause", history[0].Approval)
	}
}

// One turn's delete_trigger calls, each approved on its own card, run at
// once (prod chat 4d6e6e12 made 14). Each deletes a different activation of
// the same owner, so none may abort another: under SERIALIZABLE they all
// failed with 40001 for every retry.
func TestAgentActivationConcurrentDeletesAllApply(t *testing.T) {
	testkit.Slow(t, "DB-backed concurrent activation deletes")
	env := setupTriggerTest(t)
	env.saveWorkflow(t, "triage", declaringWorkflowYAML)
	env.setApprovalMode(t, nil, automationpolicy.ApprovalNever)
	machine := env.daemonID
	message := "Run nightly checks"
	const n = 10
	ids := make([]string, n)
	hashes := make([]string, n)
	for i := range ids {
		workflow := fmt.Sprintf("triage-%d", i)
		env.saveWorkflow(t, workflow, declaringWorkflowYAML)
		create := tools.ActivationParams{Name: fmt.Sprintf("nightly-%d", i), Workflow: workflow, WorkflowTrigger: "nightly", ProjectID: env.projectID, MachineID: &machine, Message: &message}
		created, err := env.svc.ManageActivation(env.ctx, env.userID, tools.ToolCreateTriggerActivation, create, "")
		require.NoError(t, err)
		ids[i] = created.ID
	}
	// The cards are raised first, as a turn raises them, then approved
	// together.
	for i, id := range ids {
		card, err := env.svc.PrepareActivation(env.ctx, env.userID, tools.ToolDeleteTrigger, tools.ActivationParams{TriggerID: id})
		require.NoError(t, err)
		require.True(t, card.CardRequired)
		hashes[i] = card.Hash
	}

	// The schedule delete is a Temporal call made inside the transaction, so
	// in prod every delete's transaction is open while the others run. Hold
	// each first attempt there until all n have arrived: every transaction
	// has then read what it reads and none has written yet, the overlap that
	// makes a conflict certain if the transactions can conflict at all. Each
	// attempt calls Delete once, so a retry shows as an extra call.
	var attempts atomic.Int32
	arrived := make(chan struct{})
	var arrivedOnce sync.Once
	env.backend.deleteHook = func(context.Context, string) {
		if attempts.Add(1) == n {
			arrivedOnce.Do(func() { close(arrived) })
		}
		select {
		case <-arrived:
		case <-time.After(10 * time.Second):
		}
	}

	var wg sync.WaitGroup
	errs := make([]error, n)
	for i, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = env.svc.ManageActivation(env.ctx, env.userID, tools.ToolDeleteTrigger, tools.ActivationParams{TriggerID: id}, hashes[i])
		}()
	}
	wg.Wait()
	for i, err := range errs {
		require.NoError(t, err, "delete %d", i)
	}
	require.EqualValues(t, n, attempts.Load(), "a delete's transaction was aborted and re-run: deletes of different activations conflicted")
	for _, id := range ids {
		_, err := store.GetTrigger(env.ctx, env.repo.ORM(), id)
		require.ErrorIs(t, err, svcerr.ErrNotFound, "trigger %s survived its delete", id)
	}
}
