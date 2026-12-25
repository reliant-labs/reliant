// Copyright (c) 2026 Reliant Labs

package app

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/client"
	"google.golang.org/protobuf/types/known/durationpb"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/waits"
	"github.com/reliant-labs/reliant/internal/waits/ghread"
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

// The worker is where wait_for executes. A factory built without the waits
// service still offers the tool, which then answers that waiting is not
// available, while the tool's own tests stay green.
func TestWorkerToolsFactoryRegistersWaits(t *testing.T) {
	t.Parallel()
	repo := db.NewTestRepo(t)
	lazy, err := client.NewLazyClient(client.Options{HostPort: "127.0.0.1:1", Namespace: "reliant"})
	require.NoError(t, err)
	t.Cleanup(lazy.Close)

	deps := WorkerToolsFactoryDeps{
		DB:            repo.ORM(),
		Updates:       &chatupdates.MockService{},
		Triggers:      &WorkerTrigger{},
		Credentials:   &WorkerIntegrationCredentials{},
		CatalogSearch: &WorkerCatalogSearch{},
		Router:        &WorkerDaemonRouter{NATSDaemonRouter: &toolexec.NATSDaemonRouter{}},
		Temporal:      &TemporalClient{Client: lazy, Namespace: "reliant"},
		Logger:        slog.New(slog.DiscardHandler),
		Config:        &config.Config{},
		WaitLimits:    waits.Limits{PerChat: 1},
	}
	_, err = NewWorkerToolsFactory(deps)
	require.ErrorContains(t, err, "WaitGitHub is required")

	// Time conditions read no GitHub.
	deps.WaitGitHub = &ghread.Reader{}
	factory, err := NewWorkerToolsFactory(deps)
	require.NoError(t, err)

	ctx := context.WithValue(t.Context(), auth.UserIDContextKey, "test-user")
	chatID, threadID, now := uuid.NewString(), uuid.NewString(), time.Now()
	reads := rowreads.Of(repo)
	require.NoError(t, reads.CreateChat(ctx, &db.Chat{
		ID: chatID, Title: "t", ProjectID: "test-project", UserID: "test-user",
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	_, err = reads.CreateThread(ctx, &core.Thread{ID: threadID, ChatID: chatID, Origin: core.ThreadOriginMain})
	require.NoError(t, err)

	waitFor := func(call string) tools.ToolResponse {
		resp, err := factory.WaitFor().Run(rctx.NewToolContext(ctx, chatID, threadID, nil, nil), tools.ToolCall{
			ID: call, Name: tools.ToolWaitFor,
			Input: `{"conditions":[{"kind":"time.after","duration":"1h"}],"timeout":"2h"}`,
		})
		require.NoError(t, err)
		return resp
	}
	resp := waitFor("call-1")
	require.False(t, resp.IsError, resp.Content)
	stored, err := store.NewWaitExtStore(repo.ORM()).GetWaitByToolCall(ctx, chatID, "call-1")
	require.NoError(t, err)
	require.NotNil(t, stored, "wait_for on the worker stores the wait the scanner checks")
	assert.Equal(t, core.WaitOpen, stored.State)

	resp = waitFor("call-2")
	require.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "already has 1 open waits", "the worker's configured caps apply")
}
