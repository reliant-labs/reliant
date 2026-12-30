// Copyright (c) 2026 Reliant Labs
package chat

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/runstart"
	"github.com/reliant-labs/reliant/internal/store"
)

// Only a new chat asks whether its end user is still there. A branch of an
// existing one, and the branch's first send, keep the id and its limits; a new
// chat for them is refused with a reason.
func TestAChatOfADeletedEndUserBranchesAndStartsAsBefore(t *testing.T) {
	e := newStartDaemonEnv(t)
	endUsers := store.NewEngineEndUserExtStore(e.repo.ORM())
	_, err := endUsers.InsertEngineEndUserIfAbsent(e.ctx, &core.EndUser{ID: "eu-1", OrgID: "org-1", ExternalID: "cust-1"})
	require.NoError(t, err)
	owner := e.ctx
	e.ctx = runstart.WithEndUser(owner, "eu-1")
	chat := e.startNoMachine(t)
	e.ctx = owner
	deleted, err := endUsers.DeleteEngineEndUserInOrg(e.ctx, "org-1", "eu-1")
	require.NoError(t, err)
	require.True(t, deleted)

	branched, err := e.branch(t, chat.ID, nil)
	require.NoError(t, err)
	branchID := branched.Msg.GetChat().GetId()
	_, err = e.start(t, func(r *reliantv1.StartChatRequest) { r.ChatId = &branchID })
	require.NoError(t, err)

	branch, err := store.GetChat(e.ctx, e.repo.ORM(), branchID)
	require.NoError(t, err)
	require.NotNil(t, branch.EndUserID)
	require.Equal(t, "eu-1", *branch.EndUserID)
	run, err := store.LoadWorkflow(e.ctx, e.repo.ORM(), branch.MainThreadID())
	require.NoError(t, err)
	require.NotNil(t, run.EndUserID)
	require.Equal(t, "eu-1", *run.EndUserID)

	e.ctx = runstart.WithEndUser(owner, "eu-1")
	_, err = e.start(t, func(r *reliantv1.StartChatRequest) { r.NoMachine = boolPtr(true) })
	require.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)
	require.ErrorContains(t, err, "the end user this run is for was deleted; nothing was started")
	// The run service releases the start's idempotency key for one of these.
	require.ErrorAs(t, err, new(*launch.ValidationError))
}
