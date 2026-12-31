package engine_end_user_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/config"
	engine "github.com/reliant-labs/reliant/internal/handlers/engine_end_user"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
	"github.com/stretchr/testify/require"
)

// Pausing here reproduces a replica that resolved the row before deletion,
// but has not yet acquired the shared database lifecycle protection.
type pausedLifecycle struct {
	engine.Lifecycle
	entered chan struct{}
	resume  chan struct{}
}

func (p pausedLifecycle) WithEngineEndUserLifecycle(ctx context.Context, org, id string, fn func(context.Context) error) error {
	close(p.entered)
	<-p.resume
	return p.Lifecycle.WithEngineEndUserLifecycle(ctx, org, id, fn)
}

func TestDeletePrecludesMintAfterLookup(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	eu, err := f.users.Resolve(context.Background(), "acme", "customer")
	require.NoError(t, err)
	pause := pausedLifecycle{Lifecycle: store.NewEngineEndUserExtStore(f.env.ORM), entered: make(chan struct{}), resume: make(chan struct{})}
	mint := engine.NewTestEngineEndUser(t, engine.WithEngineEndUserDeps(engine.Deps{
		Logger: testkit.Logger(t), Config: config.Defaults(), EndUsers: f.users,
		Tokens: f.authority, Shredder: f.shred, Lifecycle: pause, Gate: gate{},
	}))
	ctx := f.as(t, f.acmeKey.Plaintext)
	done := make(chan error, 1)
	go func() {
		_, err := mint.CreateSessionToken(ctx, connect.NewRequest(&pb.CreateSessionTokenRequest{
			EndUser: &pb.CreateSessionTokenRequest_EndUserId{EndUserId: eu.ID}, Scopes: []string{"runs:read"},
		}))
		done <- err
	}()
	testkit.Receive(t, "lifecycle barrier", pause.entered)
	_, err = f.svc.DeleteEndUser(ctx, connect.NewRequest(&pb.DeleteEndUserRequest{EndUser: &pb.DeleteEndUserRequest_EndUserId{EndUserId: eu.ID}}))
	close(pause.resume)
	require.NoError(t, err)
	require.True(t, svcerr.IsNotFound(testkit.Receive(t, "lifecycle barrier", done)))
}

type pausedExchange struct {
	engine.Tokens
	entered chan struct{}
	resume  chan struct{}
}

func (p pausedExchange) ExchangeEndUserSessionToken(ctx context.Context, req tokenauthority.EndUserSessionRequest) (tokenauthority.EndUserSession, error) {
	close(p.entered)
	<-p.resume
	return p.Tokens.ExchangeEndUserSessionToken(ctx, req)
}

func TestDeleteRevokesConcurrentExchange(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	eu, err := f.users.Resolve(context.Background(), "acme", "customer")
	require.NoError(t, err)
	exchange := pausedExchange{Tokens: f.authority, entered: make(chan struct{}), resume: make(chan struct{})}
	mint := engine.NewTestEngineEndUser(t, engine.WithEngineEndUserDeps(engine.Deps{
		Logger: testkit.Logger(t), Config: config.Defaults(), EndUsers: f.users,
		Tokens: exchange, Shredder: f.shred, Lifecycle: store.NewEngineEndUserExtStore(f.env.ORM), Gate: gate{},
	}))
	ctx := f.as(t, f.acmeKey.Plaintext)
	minted := make(chan *connect.Response[pb.CreateSessionTokenResponse], 1)
	mintErr := make(chan error, 1)
	go func() {
		resp, err := mint.CreateSessionToken(ctx, connect.NewRequest(&pb.CreateSessionTokenRequest{
			EndUser: &pb.CreateSessionTokenRequest_EndUserId{EndUserId: eu.ID}, Scopes: []string{string(fat.ScopeRunsRead)},
		}))
		minted <- resp
		mintErr <- err
	}()
	testkit.Receive(t, "lifecycle barrier", exchange.entered)
	deleted := make(chan error, 1)
	go func() {
		_, err := f.svc.DeleteEndUser(ctx, connect.NewRequest(&pb.DeleteEndUserRequest{EndUser: &pb.DeleteEndUserRequest_EndUserId{EndUserId: eu.ID}}))
		deleted <- err
	}()
	close(exchange.resume)
	require.NoError(t, testkit.Receive(t, "lifecycle barrier", mintErr))
	require.NoError(t, testkit.Receive(t, "lifecycle barrier", deleted))
	resp := testkit.Receive(t, "lifecycle barrier", minted)
	_, err = f.authority.Introspect(context.Background(), resp.Msg.Token)
	require.Error(t, err, "delete must revoke even a concurrent exchange")
}
