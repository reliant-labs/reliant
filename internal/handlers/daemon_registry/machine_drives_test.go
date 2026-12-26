package daemon_registry_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db/core"
	daemon_registry "github.com/reliant-labs/reliant/internal/handlers/daemon_registry"
)

func TestGetMachineDrives_Generated(t *testing.T) {
	t.Parallel()
	svc := daemon_registry.NewTestDaemonRegistry(t, daemon_registry.WithDaemonRegistryDeps(registryWithDaemons()))
	authed := daemon_registry.AuthedContext(t)
	get := func(id string) *connect.Request[pb.GetMachineDrivesRequest] {
		return connect.NewRequest(&pb.GetMachineDrivesRequest{DaemonId: id})
	}
	tdd.RunRPCCases(t, []tdd.RPCCase[pb.GetMachineDrivesRequest, pb.GetMachineDrivesResponse]{
		{Name: "unauthenticated caller is rejected", Req: get("offline"), Ctx: context.Background(), WantErr: connect.CodeUnauthenticated},
		{Name: "daemon_id is required", Req: get(""), Ctx: authed, WantErr: connect.CodeInvalidArgument},
		{Name: "another user's machine is not found", Req: get("theirs"), Ctx: authed, WantErr: connect.CodeNotFound},
		{Name: "a server that keeps none says so", Req: get("offline"), Ctx: authed, WantErr: connect.CodeUnavailable},
	}, svc.GetMachineDrives)
}

func TestGetMachineDrives(t *testing.T) {
	t.Parallel()
	kept := core.MachineDrives{}
	deps := registryWithDaemons()
	deps.Drives = &daemon_registry.MockMachineDrives{GetMachineDrivesFunc: func(_ context.Context, userID, daemonID string) (core.MachineDrives, error) {
		assert.Equal(t, "test-user offline", userID+" "+daemonID)
		return kept, nil
	}}
	svc := daemon_registry.NewTestDaemonRegistry(t, daemon_registry.WithDaemonRegistryDeps(deps))
	get := func() *pb.GetMachineDrivesResponse {
		t.Helper()
		resp, err := svc.GetMachineDrives(daemon_registry.AuthedContext(t), connect.NewRequest(&pb.GetMachineDrivesRequest{DaemonId: "offline"}))
		require.NoError(t, err)
		return resp.Msg
	}
	assert.Nil(t, get().Report, "a machine that reported none")
	assert.False(t, get().SudoAllowed)

	// Written by a newer gateway.
	kept = core.MachineDrives{SudoAllowed: true, Report: `{"readAtMs":"7","drives":[{"name":"nvme1n1","percentageUsed":80,"later":1}]}`}
	got := get()
	assert.True(t, got.SudoAllowed)
	require.Len(t, got.Report.Drives, 1)
	assert.Equal(t, uint32(80), got.Report.Drives[0].GetPercentageUsed())
	assert.Nil(t, got.Report.Drives[0].MediaErrors)
}

// TestSetMachineDriveSudo: whether root is used on a machine is its owner's to
// say, in person. Everything else that can act as the owner is refused.
func TestSetMachineDriveSudo(t *testing.T) {
	t.Parallel()
	var set []bool
	deps := registryWithDaemons()
	deps.Drives = &daemon_registry.MockMachineDrives{SetMachineDriveSudoFunc: func(_ context.Context, userID, daemonID string, allowed bool) error {
		assert.Equal(t, "test-user offline", userID+" "+daemonID)
		set = append(set, allowed)
		return nil
	}}
	svc := daemon_registry.NewTestDaemonRegistry(t, daemon_registry.WithDaemonRegistryDeps(deps))
	call := func(ctx context.Context, id string, allowed bool) connect.Code {
		_, err := svc.SetMachineDriveSudo(ctx, connect.NewRequest(&pb.SetMachineDriveSudoRequest{DaemonId: id, Allowed: allowed}))
		if err == nil {
			return 0
		}
		return svcerr.Code(err)
	}
	authed := daemon_registry.AuthedContext(t)
	person := auth.WithCredential(authed, auth.CredentialSession)

	assert.Equal(t, connect.CodeUnauthenticated, call(context.Background(), "offline", true))
	for name, c := range map[string]auth.Credential{
		"the CLI login, or a machine's own credential": auth.CredentialAccessToken,
		"an OAuth client": auth.CredentialOAuthClient,
		"unclassified":    auth.CredentialUnknown,
	} {
		assert.Equal(t, connect.CodePermissionDenied, call(auth.WithCredential(authed, c), "offline", true), name)
	}
	// What an agent's in-process call carries: no credential, and an approval.
	agent := auth.WithCredential(authed, auth.CredentialUnknown)
	assert.Equal(t, connect.CodePermissionDenied, call(auth.WithApprovedCard(agent, "call-1"), "offline", true), "an agent with an approved card")
	assert.Equal(t, connect.CodePermissionDenied, call(auth.WithStandingApproval(agent), "offline", true), "an agent with a standing approval")
	assert.Equal(t, connect.CodeNotFound, call(person, "theirs", true))
	assert.Equal(t, connect.CodeInvalidArgument, call(person, "", true))
	require.Empty(t, set)

	assert.Zero(t, call(person, "offline", true))
	assert.Zero(t, call(person, "offline", false))
	assert.Equal(t, []bool{true, false}, set)
}
