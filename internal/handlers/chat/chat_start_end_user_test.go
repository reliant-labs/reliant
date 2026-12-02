// Copyright (c) 2026 Reliant Labs
package chat

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/runstart"
	"github.com/reliant-labs/reliant/internal/store"
)

// A new chat started for a Reliant Engine end user (the run service puts the
// end user it resolved on the context, runstart.WithEndUser) is attributed
// to them, and so is its run (the run-insert trigger copies the chat's). A
// start without one attributes nothing.
func TestStartChatAttributesTheEndUserOnTheContext(t *testing.T) {
	e := newStartDaemonEnv(t)
	eu := &core.EndUser{ID: "eu-1", OrgID: "org-1", ExternalID: "cust-1", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	_, err := store.NewEngineEndUserExtStore(e.repo.ORM()).InsertEngineEndUserIfAbsent(e.ctx, eu)
	require.NoError(t, err)

	plain := e.startNoMachine(t)
	require.Nil(t, plain.EndUserID)

	e.ctx = runstart.WithEndUser(e.ctx, "eu-1")
	resp, err := e.start(t, func(r *reliantv1.StartChatRequest) { r.NoMachine = boolPtr(true) })
	require.NoError(t, err)
	chat, err := store.GetChat(e.ctx, e.repo.ORM(), resp.Msg.GetChat().GetId())
	require.NoError(t, err)
	require.NotNil(t, chat.EndUserID)
	require.Equal(t, "eu-1", *chat.EndUserID)
	run, err := store.LoadWorkflow(e.ctx, e.repo.ORM(), resp.Msg.GetWorkflowId())
	require.NoError(t, err)
	require.NotNil(t, run.EndUserID)
	require.Equal(t, "eu-1", *run.EndUserID)
}
