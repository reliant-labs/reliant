package connection_test

import (
	"context"
	"log/slog"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db/core"
	connection "github.com/reliant-labs/reliant/internal/handlers/connection"
)

// signedIn is userID's request made with credential c.
func signedIn(userID string, c auth.Credential) context.Context {
	return auth.WithCredential(context.WithValue(context.Background(), auth.UserIDContextKey, userID), c)
}

// Minting a token that acts as the caller is a person's decision: only a
// person signed in to the app reaches the mint, and the connection is the
// caller's own.
func TestCreateReliantTokenConnection_OnlyAPersonMints(t *testing.T) {
	req := &pb.CreateReliantTokenConnectionRequest{IntegrationId: "reliant_cloud", Name: "Security feed"}
	env := "env-prod"
	req.EnvironmentId = &env

	for name, credential := range map[string]auth.Credential{
		"browser session": auth.CredentialBrowserSession,
		"app session":     auth.CredentialSession,
	} {
		t.Run(name, func(t *testing.T) {
			stub := &connection.StubConnections{CreateReliantTokenFunc: func(_ context.Context, p connections.CreateReliantTokenParams) (*core.Connection, error) {
				return &core.Connection{ID: "conn_1", UserID: p.UserID, IntegrationID: p.IntegrationID, Name: p.Name, AuthKind: core.ConnectionAuthAPIKey}, nil
			}}
			svc := connection.NewTestConnection(t, connection.WithConnectionDeps(connection.Deps{Logger: slog.Default(), Config: &config.Config{}, Chats: &connection.StubChats{}, Connections: stub}))
			resp, err := svc.CreateReliantTokenConnection(signedIn("alice", credential), connect.NewRequest(req))
			require.NoError(t, err)
			require.Equal(t, "conn_1", resp.Msg.GetConnection().GetId())
			calls := stub.Calls("CreateReliantToken")
			require.Len(t, calls, 1)
			require.Equal(t, connections.CreateReliantTokenParams{
				UserID: "alice", IntegrationID: "reliant_cloud", Name: "Security feed", EnvironmentID: "env-prod",
			}, calls[0].Args[1])
		})
	}

	for name, credential := range map[string]auth.Credential{
		"access token (CLI login, daemon)": auth.CredentialAccessToken,
		"OAuth client":                     auth.CredentialOAuthClient,
		"unclassified":                     auth.CredentialUnknown,
	} {
		t.Run("refuses "+name, func(t *testing.T) {
			stub := &connection.StubConnections{}
			svc := connection.NewTestConnection(t, connection.WithConnectionDeps(connection.Deps{Logger: slog.Default(), Config: &config.Config{}, Chats: &connection.StubChats{}, Connections: stub}))
			_, err := svc.CreateReliantTokenConnection(signedIn("alice", credential), connect.NewRequest(req))
			require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err), "%v", err)
			require.Empty(t, stub.Calls("CreateReliantToken"), "nothing is minted")
		})
	}

	t.Run("refuses an anonymous caller", func(t *testing.T) {
		stub := &connection.StubConnections{}
		svc := connection.NewTestConnection(t, connection.WithConnectionDeps(connection.Deps{Logger: slog.Default(), Config: &config.Config{}, Chats: &connection.StubChats{}, Connections: stub}))
		_, err := svc.CreateReliantTokenConnection(context.Background(), connect.NewRequest(req))
		require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
		require.Empty(t, stub.Calls("CreateReliantToken"))
	})
}

// The service's typed refusals keep their codes on the wire.
func TestCreateReliantTokenConnection_MapsRefusals(t *testing.T) {
	stub := &connection.StubConnections{CreateReliantTokenFunc: func(context.Context, connections.CreateReliantTokenParams) (*core.Connection, error) {
		return nil, &connections.Error{Code: connections.CodePermissionDenied, Message: "your organization permissions do not include vuln:read"}
	}}
	svc := connection.NewTestConnection(t, connection.WithConnectionDeps(connection.Deps{Logger: slog.Default(), Config: &config.Config{}, Chats: &connection.StubChats{}, Connections: stub}))
	_, err := svc.CreateReliantTokenConnection(signedIn("alice", auth.CredentialBrowserSession),
		connect.NewRequest(&pb.CreateReliantTokenConnectionRequest{IntegrationId: "reliant_cloud", Name: "x"}))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	require.Contains(t, err.Error(), "vuln:read")
}
