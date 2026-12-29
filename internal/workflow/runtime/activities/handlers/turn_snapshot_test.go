// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

func (w *wireThread) recordedTurn() (string, bool) {
	w.t.Helper()
	raw, found, err := store.GetThreadRequestSnapshot(context.Background(), w.h.Repo().ORM(), w.thread)
	require.NoError(w.t, err)
	return raw, found
}

// The run's JWT, and the messages only that turn was given, are not kept.
func TestTurnSnapshot_KeepsNoCredentialAndNoTurnInput(t *testing.T) {
	t.Parallel()
	w := newWireThread(t, "snap-secrets")
	w.turn(w.turnInput(func(r *RuntimeContext, a *reliantv1.CallLLMArgs) {
		r.UserJWT = "eyJhbGciOi.secret.jwt"
		a.Messages = []*reliantv1.CallLLMMessageInput{{Role: "user", Content: "injected once"}}
	}))
	raw, found := w.recordedTurn()
	require.True(t, found)
	assert.NotContains(t, raw, "secret")
	assert.NotContains(t, raw, "injected once")

	turn, err := decodeTurnSnapshot(raw)
	require.NoError(t, err)
	again, err := turn.encode()
	require.NoError(t, err)
	assert.Equal(t, raw, again, "a snapshot survives its own round trip")
}

// A turn the provider refused leaves the last served one in place.
func TestTurnSnapshot_KeepsTheLastServedTurn(t *testing.T) {
	t.Parallel()
	w := newWireThread(t, "snap-refused")
	w.turn(w.turnInput())
	before, found := w.recordedTurn()
	require.True(t, found)

	w.reply(wireReply{status: http.StatusBadRequest, body: `{"type":"error","error":{"type":"invalid_request_error","message":"no such model"}}`})
	var out CallLLMOutput
	err := w.h.ExecuteActivity(w.callLLM().Execute, w.turnInput(func(_ *RuntimeContext, a *reliantv1.CallLLMArgs) {
		a.SystemPrompt = &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: "a broken agent"}}
	}), &out)
	require.Error(t, err)
	after, _ := w.recordedTurn()
	assert.Equal(t, before, after)
}

func TestTurnSnapshot_AFailedWriteDoesNotFailTheTurn(t *testing.T) {
	t.Parallel()
	w := newWireThread(t, "snap-db-down")
	w.recorded = &MockThreadTurns{PutThreadRequestSnapshotFunc: func(context.Context, string, string, time.Time) error {
		return errors.New("the database is down")
	}}
	assert.Equal(t, "ok", w.turn(w.turnInput()).GetResponseText())
}

// Not parallel: it shortens the package's write timeout.
func TestTurnSnapshot_ASlowWriteIsCut(t *testing.T) {
	prev := turnSnapshotWriteTimeout
	turnSnapshotWriteTimeout = 20 * time.Millisecond
	t.Cleanup(func() { turnSnapshotWriteTimeout = prev })
	w := newWireThread(t, "snap-slow")
	w.recorded = &MockThreadTurns{PutThreadRequestSnapshotFunc: func(ctx context.Context, _, _ string, _ time.Time) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	assert.Equal(t, "ok", w.turn(w.turnInput()).GetResponseText())
}

func TestTurnSnapshot_OutlivesACancelledTurn(t *testing.T) {
	t.Parallel()
	w := newWireThread(t, "snap-cancelled")
	runInActivity(t, w.h, func(ctx context.Context) error {
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		w.callLLM().recordTurnSnapshot(ctx, w.chat.ID, w.thread, turnOn(&reliantv1.ModelSelector{Id: "m"}))
		return nil
	})
	_, found := w.recordedTurn()
	assert.True(t, found)
}

// What shaped the prompt is the turn's; only who serves it is read live.
func TestTurnSnapshot_ForCompactionKeepsTheTurnsShape(t *testing.T) {
	t.Parallel()
	turn := turnOn(&reliantv1.ModelSelector{Id: "m"})
	turn.Runtime = turnRuntime{
		SpawnDepth: 1, ParentPermission: "readonly", ToolGrants: []string{"a"}, Unattended: true, CatalogPin: "pin",
		ProjectPath: "/p", ProviderPreference: []string{"claude"}, ExcludeAmbientMemory: true,
	}
	policy := types.FailoverPolicy{FallbackModel: routeFallback}
	rtx, args := turn.forCompaction(RuntimeContext{ChatID: "c", Thread: "t", UserJWT: "jwt", Failover: policy, ToolGrants: []string{"b"}, ProviderPreference: []string{"codex"}})
	assert.Equal(t, RuntimeContext{
		ChatID: "c", Thread: "t", UserJWT: "jwt", Failover: policy,
		SpawnDepth: 1, ParentPermission: "readonly", ToolGrants: []string{"a"}, Unattended: true, CatalogPin: "pin",
		ProjectPath: "/p", ProviderPreference: []string{"claude"}, ExcludeAmbientMemory: true,
	}, rtx)
	assert.Same(t, turn.Args, args)
}
