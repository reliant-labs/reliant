// Copyright (c) 2026 Reliant Labs

package app

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	natstest "github.com/nats-io/nats-server/v2/test"
	"github.com/reliant-labs/forge/pkg/graphkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/client"
	"google.golang.org/protobuf/types/known/durationpb"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/nomachine"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/waits"
	"github.com/reliant-labs/reliant/pkg/config"
)

// The worker's wait caps are its config's, and an unset (0) cap is the
// built-in default, never "unlimited".
func TestWaitLimits(t *testing.T) {
	t.Parallel()
	assert.Equal(t, waits.Limits{PerChat: 2, PerOrg: 50, MaxConditions: 4, MaxTimeout: 48 * time.Hour},
		WaitLimits(&configv1.WorkerConfig{WaitMaxOpenPerChat: 2, WaitMaxOpenPerOrg: 50, WaitMaxConditions: 4,
			WaitMaxTimeout: durationpb.New(48 * time.Hour)}))
	assert.Equal(t, waits.Limits{}, WaitLimits(nil), "nil config: zero limits, which waits.New reads as its defaults")
}

// The worker is where wait_for executes. This builds the worker's executor as
// the worker root does (app.Graph, compose.go) and calls the tool through it:
// a worker that never hands its tools the waits service still offers wait_for,
// which then answers that waiting is not available, while the tool's own
// tests stay green. Only the Temporal dial is swapped, for a lazy client.
func TestWorkerExecutesWaitFor(t *testing.T) {
	// Process-wide state the graph installs, restored for the tests after this.
	t.Cleanup(func() {
		authz.SetProcessMembership(nil)
		orgpolicy.SetProcessResolver(nil)
		drivers.InitializeOrgMembership(nil)
	})

	natsOpts := natstest.DefaultTestOptions
	natsOpts.Port = -1
	natsOpts.JetStream = true
	natsOpts.StoreDir = t.TempDir()
	natsSrv := natstest.RunServer(&natsOpts)
	t.Cleanup(natsSrv.Shutdown)
	require.True(t, natsSrv.ReadyForConnections(5*time.Second))

	env := storetest.New(t)
	g := &Graph{
		Ctx: t.Context(), Cfg: &config.Config{}, Log: slog.New(slog.DiscardHandler),
		ServerProcessConfig: &config.ServerProcessConfig{
			DataDir:      t.TempDir(),
			Analytics:    &configv1.AnalyticsConfig{Disabled: true},
			Network:      &configv1.NetworkConfig{},
			Integrations: &configv1.IntegrationsConfig{VaultKey: "v1:c3VyZmFjZS12YXVsdC1rZXktMzItYnl0ZXMtbG9uZyE="},
			Temporal:     &configv1.TemporalConfig{Host: "127.0.0.1", Port: 1, Namespace: "reliant"},
			Nats:         &configv1.NatsConfig{Url: natsSrv.ClientURL()},
		},
		WorkerConfig: &config.WorkerConfig{WaitMaxOpenPerChat: 1},
		DatabaseConfig: &config.DatabaseConfig{
			DatabaseDriver: "postgres", DatabaseUrl: env.DSN,
			DbMaxOpenConns: 4, DbMaxIdleConns: 1, DbSchemaWaitSeconds: 5,
		},
	}
	lazyDial := func(_ context.Context, cfg temporal.ExternalClientConfig) (client.Client, error) {
		return client.NewLazyClient(client.Options{
			HostPort: fmt.Sprintf("%s:%d", cfg.Host, cfg.Port), Namespace: cfg.Namespace,
		})
	}
	var executor *toolexec.RemoteExecutor
	require.NoError(t, graphkit.Catch(func() {
		graphkit.Get(&g.b, &g.m.TemporalClient, "temporal_client", func() (*TemporalClient, error) {
			return newTemporalClient(TemporalClientDeps{
				DB:  g.ORM(),
				Ctx: g.Ctx, Temporal: g.ServerProcessConfig.GetTemporal(), PayloadStore: g.PayloadStore(), NATS: g.NATSConn(),
			}, lazyDial)
		}, nil)
		executor = g.RemoteExecutor()
	}))
	t.Cleanup(func() {
		_ = g.TemporalClient().Close(context.Background())
		_ = g.NATSConn().Close(context.Background())
		_ = g.DBPools().Close(context.Background())
	})

	chatID, threadID, now := uuid.NewString(), uuid.NewString(), time.Now()
	reads := rowreads.Of(env.Repo)
	require.NoError(t, reads.CreateChat(t.Context(), &core.Chat{
		ID: chatID, Title: "t", ProjectID: storetest.SeedProjectID, UserID: storetest.SeedUserID,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	_, err := reads.CreateThread(t.Context(), &core.Thread{ID: threadID, ChatID: chatID, Origin: core.ThreadOriginMain})
	require.NoError(t, err)

	// A turn of a run with no machine, entitled to the wait tools. A time
	// condition reads no GitHub.
	ctx := tools.WithCapabilities(nomachine.With(t.Context()), &tools.Capabilities{
		Permission: tools.PermissionMutating, Offered: []string{tools.ToolWaitFor}, NoMachine: true,
		EntitledFeatures: []string{string(featuregate.Wait)},
	})
	waitFor := func(call string) *toolexec.ToolResult {
		res, err := executor.ExecuteTool(ctx, &toolexec.ToolRequest{
			UserID: storetest.SeedUserID, ChatID: chatID, Thread: threadID, ProjectID: storetest.SeedProjectID,
			ToolName: tools.ToolWaitFor, ToolCallID: call,
			ToolInput: `{"conditions":[{"kind":"time.after","duration":"1h"}],"timeout":"2h"}`,
		})
		require.NoError(t, err)
		return res
	}
	res := waitFor("call-1")
	require.False(t, res.IsError, res.Content)
	stored, err := store.NewWaitExtStore(env.ORM).GetWaitByToolCall(t.Context(), chatID, "call-1")
	require.NoError(t, err)
	require.NotNil(t, stored, "wait_for on the worker stores the wait its scanner checks")
	assert.Equal(t, core.WaitOpen, stored.State)

	res = waitFor("call-2")
	require.True(t, res.IsError)
	assert.Contains(t, res.Content, "already has 1 open waits", "the caps are the worker's config's")
}

// A worker with no GitHub reader for waits fails to build: the nil would
// otherwise pass waits.New's check inside its interface and fail at the first
// wait.
func TestWorkerToolsFactoryNeedsWaitGitHub(t *testing.T) {
	t.Parallel()
	_, err := NewWorkerToolsFactory(WorkerToolsFactoryDeps{
		DB: db.NewTestRepo(t).ORM(), Logger: slog.New(slog.DiscardHandler), Config: &config.Config{},
		Router: &WorkerDaemonRouter{NATSDaemonRouter: &toolexec.NATSDaemonRouter{}}, Temporal: &TemporalClient{},
	})
	require.ErrorContains(t, err, "WaitGitHub is required")
}
