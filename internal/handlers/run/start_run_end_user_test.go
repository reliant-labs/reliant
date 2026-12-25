package run_test

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	run "github.com/reliant-labs/reliant/internal/handlers/run"
	"github.com/reliant-labs/reliant/internal/runstart"
)

// An in-process start for a Reliant Engine end user (Options.EndUserID)
// reaches the chat service on the start's context (runstart.WithEndUser),
// never on the public StartChatRequest; a start in a session, whose chat's
// end user was fixed at its creation, is refused.
func TestStartCarriesTheEndUserToTheNewChat(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t, proceedUnder("g1"), nil, nil)
	req := keyedStart("unused")
	req.IdempotencyKey = nil

	_, err := f.svc.Start(run.AuthedContext(t), req, runstart.Options{EndUserID: "eu-1"})
	require.NoError(t, err)
	calls := f.chats.StartChatCalls()
	require.Len(t, calls, 1)
	got, ok := runstart.EndUserFrom(calls[0].Ctx)
	require.True(t, ok)
	require.Equal(t, "eu-1", got)

	_, err = f.svc.Start(run.AuthedContext(t), req, runstart.Options{})
	require.NoError(t, err)
	_, ok = runstart.EndUserFrom(f.chats.StartChatCalls()[1].Ctx)
	require.False(t, ok, "no end user attributes nothing")

	req.SessionId = "chat-1"
	_, err = f.svc.Start(run.AuthedContext(t), req, runstart.Options{EndUserID: "eu-1"})
	require.True(t, svcerr.IsInvalidArgument(err), "%v", err)
}

// A Reliant Engine start names its project, the published version it runs
// and the app that started it: the project rides the StartChatRequest (so
// StartChat decides whether the caller may write it), the version and the app
// ride the context (runstart.WithCatalogPin, WithEngineApp), never a public
// request field. A start in a session takes none of them.
func TestStartCarriesTheEngineLaunchToTheNewChat(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t, proceedUnder("g1"), nil, nil)
	req := keyedStart("unused")
	req.IdempotencyKey = nil

	_, err := f.svc.Start(run.AuthedContext(t), req, runstart.Options{
		ProjectID: "app-project", CatalogPin: "published:ver-1", EngineAppID: "svc-1",
	})
	require.NoError(t, err)
	calls := f.chats.StartChatCalls()
	require.Len(t, calls, 1)
	require.Equal(t, "app-project", calls[0].Req.Msg.GetProjectId())
	pin, ok := runstart.CatalogPinFrom(calls[0].Ctx)
	require.True(t, ok)
	require.Equal(t, "published:ver-1", pin)
	app, ok := runstart.EngineAppFrom(calls[0].Ctx)
	require.True(t, ok)
	require.Equal(t, "svc-1", app)

	_, err = f.svc.Start(run.AuthedContext(t), req, runstart.Options{})
	require.NoError(t, err)
	_, ok = runstart.CatalogPinFrom(f.chats.StartChatCalls()[1].Ctx)
	require.False(t, ok)
	_, ok = runstart.EngineAppFrom(f.chats.StartChatCalls()[1].Ctx)
	require.False(t, ok)

	req.SessionId = "chat-1"
	for _, opts := range []runstart.Options{{ProjectID: "p"}, {CatalogPin: "published:v"}, {EngineAppID: "svc-1"}} {
		_, err = f.svc.Start(run.AuthedContext(t), req, opts)
		require.True(t, svcerr.IsInvalidArgument(err), "%+v: %v", opts, err)
	}
}
