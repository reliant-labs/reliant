// Copyright (c) 2025 Reliant Labs

package connections_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// launchedBy records the event that launched run's chat, fired by trigger
// (nil for an ad hoc launch), with payload.
func (e *env) launchedBy(run string, trigger *string, kind core.TriggerEventKind, payload map[string]any) {
	e.t.Helper()
	created, err := rowreads.WithRepo(e.repo).CreateTriggerEvent(context.Background(), &core.TriggerEvent{
		ID: uuid.NewString(), TriggerID: trigger, UserID: "alice", Kind: kind,
		DedupeKey: run, OccurredAt: time.Now().UTC(), Payload: payload,
		Outcome: core.TriggerEventLaunched, ChatID: &run,
	})
	require.NoError(e.t, err)
	require.True(e.t, created)
}

// setParams stores params on the trigger, as an activation's inputs.
func (e *env) setParams(triggerID string, params string) {
	e.t.Helper()
	_, err := e.raw.Exec(`UPDATE triggers SET params = $2::jsonb WHERE id = $1`, triggerID, params)
	require.NoError(e.t, err)
}

// A server-side repository content write is scoped to the repository of the
// activation that launched the run (owner decision c669496f, 2026-12-15): the
// GitHub event's repository when it fired for one, else the activation's own
// `repository` input. A run no activation launched is bound to none.
func TestActivationRepositoryOf(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	t.Run("a person's run is bound to none", func(t *testing.T) {
		got, err := e.resolver.ActivationRepositoryOf(ctx, e.newRun("alice"))
		require.NoError(t, err)
		require.Empty(t, got)
	})

	t.Run("a scheduled activation is bound to its repository input", func(t *testing.T) {
		trigger := e.newTrigger("alice", "github", nil)
		e.setParams(trigger, `{"repository": "acme/site", "posts_dir": "content/blog"}`)
		run := e.newRun("alice")
		e.launchedBy(run, &trigger, core.TriggerEventKindSchedule, map[string]any{"scheduled_for": "2026-12-15T10:00:00Z"})
		got, err := e.resolver.ActivationRepositoryOf(ctx, run)
		require.NoError(t, err)
		require.Equal(t, "acme/site", got)
	})

	t.Run("an event activation is bound to the event's repository, never its input", func(t *testing.T) {
		trigger := e.newTrigger("alice", "github", nil)
		e.setParams(trigger, `{"repository": "acme/site"}`)
		run := e.newRun("alice")
		e.launchedBy(run, &trigger, core.TriggerEventKindIntegration, map[string]any{
			"integration": "github", "event": "issues.opened",
			"attributes": map[string]any{"repository": "acme/app"},
		})
		got, err := e.resolver.ActivationRepositoryOf(ctx, run)
		require.NoError(t, err)
		require.Equal(t, "acme/app", got)
	})

	t.Run("an activation with no repository input is bound to none", func(t *testing.T) {
		trigger := e.newTrigger("alice", "github", nil)
		run := e.newRun("alice")
		e.launchedBy(run, &trigger, core.TriggerEventKindSchedule, nil)
		got, err := e.resolver.ActivationRepositoryOf(ctx, run)
		require.NoError(t, err)
		require.Empty(t, got)
	})

	t.Run("an unknown run is an error", func(t *testing.T) {
		_, err := e.resolver.ActivationRepositoryOf(ctx, "no-such-run")
		require.Error(t, err)
	})
}
