package app

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/authn"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
	"github.com/stretchr/testify/require"
)

// Exercise the production constructor, not a handler with an injected gate.
// Composition supplies the per-org entitlement (EngineGate): a valid app key
// of an org without Reliant Engine is refused (and no end-user row is written).
func TestProductionEndUsersFailClosedWithoutEngineEntitlement(t *testing.T) {
	env := storetest.New(t)
	g := &Graph{
		Ctx: context.Background(), Cfg: config.Defaults(), Log: testkit.Logger(t),
		DatabaseConfig: &config.DatabaseConfig{DatabaseDriver: "postgres", DatabaseUrl: env.DSN, DbMaxOpenConns: 2, DbMaxIdleConns: 1, DbSchemaWaitSeconds: 5},
	}
	svc, err := g.newEngineEndUser()
	require.NoError(t, err)
	t.Cleanup(func() { _ = g.DBPools().Close(context.Background()) })
	authority := tokenauthority.NewMemory()
	key, err := tokenauthority.MintMemoryServiceAccountKey(authority, "no-engine", "svc", fat.ScopeRunsStart, fat.ScopeRunsRead)
	require.NoError(t, err)
	claims, p, err := auth.ClaimsForAccessToken(context.Background(), authority, key.Plaintext)
	require.NoError(t, err)
	ctx := auth.VerifiedAccessToken(claims, p, authn.ChannelAuthorization).Bind(context.Background())
	_, err = svc.UpsertEndUser(ctx, connect.NewRequest(&pb.UpsertEndUserRequest{ExternalId: "customer"}))
	require.Equal(t, connect.CodePermissionDenied, svcerr.Code(err))
	reason, _ := svcerr.ReasonOf(err)
	require.Equal(t, errreason.EngineNotEnabled, reason, "%v", err)
}
