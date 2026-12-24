// Copyright (c) 2026 Reliant Labs

package trigger

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/store"
)

// The carry RPCs over a real store: the owner reads and resets it (compare
// and set on the revision read); another user reaches neither, an agent is
// refused both, and a deployment without the store answers Unavailable.
func TestActivationCarryRPCs(t *testing.T) {
	t.Parallel()
	env := setupTriggerTest(t)
	carries := store.NewWorkflowCarryExtStore(env.repo.ORM())
	env.configure(t, func(d *Deps) { d.Carries = carries })
	created, err := env.svc.CreateTrigger(env.ctx, connect.NewRequest(&reliantv1.CreateTriggerRequest{Trigger: env.definition(nil)}))
	require.NoError(t, err)
	id := created.Msg.GetTrigger().GetId()
	_, err = carries.SaveActivationCarry(context.Background(), store.ActivationCarry{TriggerID: id, Value: map[string]any{"n": 1}, RunID: "r1", RunStatus: "completed"}, 0)
	require.NoError(t, err)

	get := func(ctx context.Context) (*reliantv1.ActivationCarry, error) {
		resp, err := env.svc.GetActivationCarry(ctx, connect.NewRequest(&reliantv1.GetActivationCarryRequest{TriggerId: id}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetCarry(), nil
	}
	reset := func(ctx context.Context, expected int64) (*reliantv1.ActivationCarry, error) {
		resp, err := env.svc.ResetActivationCarry(ctx, connect.NewRequest(&reliantv1.ResetActivationCarryRequest{TriggerId: id, ExpectedRevision: expected}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetCarry(), nil
	}

	got, err := get(env.ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), got.GetRevision())
	assert.Equal(t, float64(1), got.GetValues().AsMap()["n"])

	// Another user: neither the read nor the reset reaches the trigger.
	other := context.WithValue(context.Background(), auth.UserIDContextKey, uuid.NewString())
	_, err = get(other)
	assert.Contains(t, []connect.Code{connect.CodeNotFound, connect.CodePermissionDenied}, svcerr.Code(err), "%v", err)
	_, err = reset(other, 1)
	assert.Contains(t, []connect.Code{connect.CodeNotFound, connect.CodePermissionDenied}, svcerr.Code(err), "%v", err)

	// An agent acting in a chat: refused both, even on its owner's trigger.
	agent := automationpolicy.WithActor(env.ctx, automationpolicy.Actor{ChatID: "caller", RunID: "thread", ToolCallID: "call"})
	_, err = get(agent)
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err))
	_, err = reset(agent, 1)
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err))

	still, err := get(env.ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), still.GetRevision(), "nothing above changed the carry")

	// The owner resets at the revision read; a stale reset is refused.
	cleared, err := reset(env.ctx, 1)
	require.NoError(t, err)
	assert.Equal(t, int64(2), cleared.GetRevision())
	assert.Empty(t, cleared.GetValues().AsMap())
	assert.Equal(t, env.userID, cleared.GetResetBy())
	_, err = reset(env.ctx, 1)
	assert.Equal(t, connect.CodeAborted, svcerr.Code(err))

	env.configure(t, func(d *Deps) { d.Carries = nil })
	_, err = get(env.ctx)
	assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err))
}
