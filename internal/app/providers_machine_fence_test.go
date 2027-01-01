// Copyright (c) 2026 Reliant Labs

package app

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	natsserver "github.com/nats-io/nats-server/v2/test"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/nomachine"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// Both processes' routers, built as the processes build them, refuse a machine
// to work for an end user's chat and give one to the owner's. A constructor
// that hands its router records which cannot say which chats have an end user
// fails here.
func TestBothProcessesDaemonRoutersRefuseAnEndUsersChat(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	now := time.Now().UTC()
	endUser := uuid.NewString()
	for id, who := range map[string]*string{"of-the-owner": nil, "for-an-end-user": &endUser} {
		require.NoError(t, rowreads.Of(env.Repo).CreateChat(context.Background(), &db.Chat{
			ID: id, Title: id, ProjectID: storetest.SeedProjectID, UserID: storetest.SeedUserID,
			EndUserID: who, State: db.ChatStateIdle, CreatedAt: now, UpdatedAt: now, LastActive: now,
		}))
	}
	opts := natsserver.DefaultTestOptions
	opts.Port = -1
	server := natsserver.RunServer(&opts)
	t.Cleanup(server.Shutdown)
	nc, err := nats.Connect(server.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)

	worker, err := NewWorkerDaemonRouter(WorkerDaemonRouterDeps{NATS: &NATSConn{Conn: nc}, DB: env.ORM, ControlPlane: &configv1.ControlPlaneConfig{}})
	require.NoError(t, err)
	api, err := NewAPIDaemonRouter(APIDaemonRouterDeps{NATS: &NATSConn{Conn: nc}, DB: env.ORM, ControlPlane: &configv1.ControlPlaneConfig{}})
	require.NoError(t, err)

	for process, router := range map[string]*toolexec.NATSDaemonRouter{"worker": worker.NATSDaemonRouter, "api": api.NATSDaemonRouter} {
		t.Cleanup(func() { _ = router.Close() })
		send := func(chatID string) error {
			return router.SendLoadProjectConfigsToDaemon(nomachine.WithChat(context.Background(), chatID), storetest.SeedUserID, "d1", "/p", "r1")
		}
		assert.ErrorIs(t, send("for-an-end-user"), nomachine.ErrNoMachine, process)
		assert.NoError(t, send("of-the-owner"), process)
	}
}
