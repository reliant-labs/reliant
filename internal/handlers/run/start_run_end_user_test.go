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
