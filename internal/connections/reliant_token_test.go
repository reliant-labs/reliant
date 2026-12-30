// Copyright (c) 2025 Reliant Labs

package connections_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/credentials/connectionvault"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/errreason"
	ormstore "github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
)

// rcloudManifest is an integration whose api_key Reliant can mint, as
// reliant_cloud's is: a literal base_url and api_key.reliant_token.
const rcloudManifest = `
id: rcloud
version: 1
display_name: RCloud
connection:
  base_url: https://admin.reliant.example
  auth:
    - api_key:
        in: header
        name: Authorization
        prefix: "Bearer "
        label: access token
        reliant_token: { scopes: [vuln:read] }
actions:
  - id: findings.list
    placement: server
    params: { type: object }
    request: { method: GET, path: /findings }
`

// rcloudAuthority is the public origin of the control plane whose tokens
// rcloud's fixed base_url accepts.
const rcloudAuthority = "https://admin.reliant.example"

// reliantTokenEnv is newEnv's database and vault with a registry that also
// holds rcloud, served by a Service that mints through minter (nil: none).
type reliantTokenEnv struct {
	*env
	svc      *connections.Service
	resolver *connections.Resolver
}

func newReliantTokenEnv(t *testing.T, minter connections.TokenMinter) *reliantTokenEnv {
	t.Helper()
	return newReliantTokenEnvWith(t, minter, rcloudAuthority, nil)
}

// newReliantTokenEnvWith is newReliantTokenEnv with the minter's token
// authority at authority, and the Service's store wrapped by wrap (nil: the
// real one).
func newReliantTokenEnvWith(t *testing.T, minter connections.TokenMinter, authority string, wrap func(connectionvault.Service) connectionvault.Service) *reliantTokenEnv {
	t.Helper()
	e := newEnv(t)
	providers, err := connections.ProvidersFromCatalog(testManifests(t, rcloudManifest), nil)
	require.NoError(t, err)
	tokens := connections.NewTokenSource(e.store, e.vault, providers, nil)
	store := e.store
	if wrap != nil {
		store = wrap(store)
	}
	svc := connections.NewService(store, e.vault, providers, tokens, nil, nil)
	if minter != nil {
		svc = svc.WithTokenMinter(minter, authority)
	}
	return &reliantTokenEnv{
		env: e, svc: svc,
		resolver: connections.NewResolver(connections.ResolverDeps{
			Owners: connections.NewOwners(e.repo.ORM()), Runs: ormstore.NewWorkflowExtStore(e.repo.ORM()), Store: e.store, Tokens: tokens,
		}),
	}
}

// credential is the Authorization header a run's call through connID carries.
func (e *reliantTokenEnv) credential(userID, connID string) string {
	e.t.Helper()
	ctx := context.Background()
	got, err := e.resolver.ForCall(ctx, connections.CallSite{RunID: e.newRun(userID), Placement: connections.PlacementServer}, connections.Ref{ConnectionID: connID})
	require.NoError(e.t, err)
	req, _ := http.NewRequest(http.MethodGet, "https://admin.reliant.example/findings", nil)
	require.NoError(e.t, got.Apply(req))
	return req.Header.Get("Authorization")
}

// The whole lifecycle against a real token store: the minted token carries
// vuln:read and nothing else, is named so Settings > Access tokens shows what
// it is for, is the credential a run sends, and dies with the connection.
func TestCreateReliantToken_MintsTheCredentialAndRevokesItOnDelete(t *testing.T) {
	authority := tokenauthority.NewMemory()
	e := newReliantTokenEnv(t, authority)
	ctx := context.Background()

	conn, err := e.svc.CreateReliantToken(ctx, connections.CreateReliantTokenParams{UserID: "alice", IntegrationID: "rcloud", Name: "Security feed"})
	require.NoError(t, err)
	require.Equal(t, "api_key", conn.AuthKind)
	require.NotNil(t, conn.MintedTokenID)

	listed, err := authority.ListForUser(ctx, "alice", "")
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.Equal(t, *conn.MintedTokenID, listed[0].ID)
	require.Equal(t, "RCloud connection: Security feed", listed[0].Name)
	require.Equal(t, []string{string(fat.ScopeVulnRead)}, listed[0].Scopes)
	require.Nil(t, listed[0].Resource, "no environment asked for: unbound")

	header := e.credential("alice", conn.ID)
	token, ok := strings.CutPrefix(header, "Bearer ")
	require.True(t, ok, "the manifest's placement: %q", header)
	principal, err := authority.Introspect(ctx, token)
	require.NoError(t, err, "the sealed credential is the minted token")
	require.Equal(t, "alice", principal.ActingUserID)

	require.NoError(t, e.svc.Delete(ctx, "alice", conn.ID))
	_, err = authority.Introspect(ctx, token)
	require.Error(t, err, "deleting the connection revokes its minted token")
	listed, err = authority.ListForUser(ctx, "alice", "")
	require.NoError(t, err)
	require.Empty(t, listed)
}

func TestCreateReliantToken_BindsTheChosenEnvironment(t *testing.T) {
	authority := tokenauthority.NewMemory()
	e := newReliantTokenEnv(t, authority)
	ctx := context.Background()

	_, err := e.svc.CreateReliantToken(ctx, connections.CreateReliantTokenParams{
		UserID: "alice", IntegrationID: "rcloud", Name: "prod only", EnvironmentID: " env-prod ",
	})
	require.NoError(t, err)
	listed, err := authority.ListForUser(ctx, "alice", "")
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.Equal(t, &fat.Resource{Kind: fat.ResourceEnvironment, ID: "env-prod"}, listed[0].Resource)
}

// A connection that cannot be saved must not leave its token behind: the
// second "Security feed" is a name collision, and its token is revoked.
func TestCreateReliantToken_RevokesTheTokenWhenTheConnectionIsNotSaved(t *testing.T) {
	authority := tokenauthority.NewMemory()
	e := newReliantTokenEnv(t, authority)
	ctx := context.Background()
	p := connections.CreateReliantTokenParams{UserID: "alice", IntegrationID: "rcloud", Name: "Security feed"}

	first, err := e.svc.CreateReliantToken(ctx, p)
	require.NoError(t, err)
	_, err = e.svc.CreateReliantToken(ctx, p)
	require.ErrorIs(t, err, connections.ErrAlreadyExists)

	listed, err := authority.ListForUser(ctx, "alice", "")
	require.NoError(t, err)
	require.Len(t, listed, 1, "only the saved connection's token is live")
	require.Equal(t, *first.MintedTokenID, listed[0].ID)
}

// rereadFails is a store whose read-back of a connection fails while failing
// is set: the commit landed, then the request was cancelled before the read.
type rereadFails struct {
	connectionvault.Service
	failing bool
}

func (s *rereadFails) GetOwnedConnection(ctx context.Context, owner core.ConnectionOwner, id string) (*core.Connection, error) {
	if s.failing {
		return nil, context.Canceled
	}
	return s.Service.GetOwnedConnection(ctx, owner, id)
}

// Once the connection is saved, its token IS the connection's credential: a
// read-back that fails after the commit is reported, but must not revoke the
// token of a connection that exists. Deleting it later still does.
func TestCreateReliantToken_KeepsTheTokenOfASavedConnectionWhenTheReadBackFails(t *testing.T) {
	authority := tokenauthority.NewMemory()
	store := &rereadFails{failing: true}
	e := newReliantTokenEnvWith(t, authority, rcloudAuthority, func(s connectionvault.Service) connectionvault.Service {
		store.Service = s
		return store
	})
	ctx := context.Background()

	_, err := e.svc.CreateReliantToken(ctx, connections.CreateReliantTokenParams{UserID: "alice", IntegrationID: "rcloud", Name: "Security feed"})
	require.Error(t, err, "the read-back failure is reported")

	var connID, tokenID string
	require.NoError(t, e.raw.QueryRow(`SELECT id, minted_token_id FROM connections WHERE user_id = 'alice' AND deleted_at IS NULL`).Scan(&connID, &tokenID))
	listed, err := authority.ListForUser(ctx, "alice", "")
	require.NoError(t, err)
	require.Len(t, listed, 1, "the saved connection's token stays live")
	require.Equal(t, tokenID, listed[0].ID)
	require.Contains(t, e.credential("alice", connID), "Bearer rlat_", "the saved connection still works")

	store.failing = false
	require.NoError(t, e.svc.Delete(ctx, "alice", connID))
	listed, err = authority.ListForUser(ctx, "alice", "")
	require.NoError(t, err)
	require.Empty(t, listed, "deleting the connection revokes its token")
}

// A token is minted only where it is accepted: the authority that issues it
// must be the integration's fixed origin. A dev or staging control plane's
// token would make a connection production refuses at its first use, so
// there the one-click path is not offered, nothing is minted, and pasting
// stays the way to connect.
func TestCreateReliantToken_OnlyWhereTheAuthorityIsTheIntegrationsOrigin(t *testing.T) {
	ctx := context.Background()
	alice := connections.CreateReliantTokenParams{UserID: "alice", IntegrationID: "rcloud", Name: "feed"}
	for _, authority := range []string{"", "https://admin.staging.reliant.example", "http://admin.reliant.example", "https://admin.reliant.example:8443", "http://localhost:8090"} {
		t.Run("authority "+authority, func(t *testing.T) {
			minter := &connections.MockTokenMinter{}
			e := newReliantTokenEnvWith(t, minter, authority, nil)
			require.False(t, rcloudMethod(t, e.svc).ReliantMints)
			_, err := e.svc.CreateReliantToken(ctx, alice)
			require.ErrorIs(t, err, connections.ErrFailedPrecondition)
			require.Empty(t, minter.Calls("MintForUser"))
		})
	}
	t.Run("the same origin spelled differently", func(t *testing.T) {
		e := newReliantTokenEnvWith(t, tokenauthority.NewMemory(), "https://Admin.Reliant.example:443/", nil)
		require.True(t, rcloudMethod(t, e.svc).ReliantMints)
		_, err := e.svc.CreateReliantToken(ctx, alice)
		require.NoError(t, err)
	})
}

// A pasted key is the user's own token: Reliant did not mint it and never
// revokes it.
func TestDelete_LeavesAPastedTokenAlone(t *testing.T) {
	minter := &connections.MockTokenMinter{}
	e := newReliantTokenEnv(t, minter)
	ctx := context.Background()

	conn, err := e.svc.CreateAPIKey(ctx, connections.CreateAPIKeyParams{
		UserID: "alice", IntegrationID: "rcloud", Name: "pasted", Kind: connections.APIKeyKindAPIKey,
		Fields: map[string]string{"api_key": "rlat_pasted"},
	})
	require.NoError(t, err)
	require.Nil(t, conn.MintedTokenID)
	require.NoError(t, e.svc.Delete(ctx, "alice", conn.ID))
	require.Empty(t, minter.Calls("RevokeForUser"))
}

func TestCreateReliantToken_Refusals(t *testing.T) {
	ctx := context.Background()
	alice := connections.CreateReliantTokenParams{UserID: "alice", IntegrationID: "rcloud", Name: "feed"}

	t.Run("no minter on this deployment", func(t *testing.T) {
		e := newReliantTokenEnv(t, nil)
		_, err := e.svc.CreateReliantToken(ctx, alice)
		require.ErrorIs(t, err, connections.ErrFailedPrecondition)
	})
	t.Run("integration without reliant_token", func(t *testing.T) {
		minter := &connections.MockTokenMinter{}
		e := newReliantTokenEnv(t, minter)
		p := alice
		p.IntegrationID = "github"
		_, err := e.svc.CreateReliantToken(ctx, p)
		require.ErrorIs(t, err, connections.ErrInvalidArgument)
		require.Empty(t, minter.Calls("MintForUser"))
	})
	t.Run("control plane refuses the mint", func(t *testing.T) {
		minter := &connections.MockTokenMinter{MintForUserFunc: func(context.Context, accesstokenclient.MintRequest) (accesstokenclient.Minted, error) {
			return accesstokenclient.Minted{}, &accesstokenclient.RPCError{Code: "permission_denied", Message: "your organization permissions do not include vuln:read"}
		}}
		e := newReliantTokenEnv(t, minter)
		_, err := e.svc.CreateReliantToken(ctx, alice)
		require.Equal(t, connections.CodePermissionDenied, connections.CodeOf(err))
		require.Contains(t, err.Error(), "vuln:read")
		require.Zero(t, e.count(`SELECT count(*) FROM connections WHERE user_id = 'alice'`))
	})
	t.Run("control plane wants an email first", func(t *testing.T) {
		refusal := &accesstokenclient.RPCError{Code: "failed_precondition", Message: "Add an email address.", Reason: errreason.AccountRequired}
		minter := &connections.MockTokenMinter{MintForUserFunc: func(context.Context, accesstokenclient.MintRequest) (accesstokenclient.Minted, error) {
			return accesstokenclient.Minted{}, refusal
		}}
		e := newReliantTokenEnv(t, minter)
		_, err := e.svc.CreateReliantToken(ctx, alice)
		require.Equal(t, connections.CodeFailedPrecondition, connections.CodeOf(err))
		require.Contains(t, svcerr.ToConnect(err).Message(), "Add an email address.")
		require.Equal(t, errreason.AccountRequired, svcerr.ToConnect(err).Meta().Get(svcerr.ReasonHeader))
		require.Zero(t, e.count(`SELECT count(*) FROM connections WHERE user_id = 'alice'`))

		// Another failed precondition names no reason, as before.
		refusal.Reason = "org_closed"
		_, err = e.svc.CreateReliantToken(ctx, alice)
		require.Equal(t, connections.CodeFailedPrecondition, connections.CodeOf(err))
		require.Empty(t, svcerr.ToConnect(err).Meta().Get(svcerr.ReasonHeader))
	})
	t.Run("token clipped below what the integration needs", func(t *testing.T) {
		minter := &connections.MockTokenMinter{
			MintForUserFunc: func(context.Context, accesstokenclient.MintRequest) (accesstokenclient.Minted, error) {
				return accesstokenclient.Minted{TokenID: "tok-clipped", Plaintext: "rlat_x", Scopes: []string{"obs:read"}}, nil
			},
			RevokeForUserFunc: func(context.Context, string, string) error { return nil },
		}
		e := newReliantTokenEnv(t, minter)
		_, err := e.svc.CreateReliantToken(ctx, alice)
		require.Equal(t, connections.CodePermissionDenied, connections.CodeOf(err))
		revoked := minter.RevokeForUserCalls()
		require.Len(t, revoked, 1)
		require.Equal(t, "alice", revoked[0].UserID)
		require.Equal(t, "tok-clipped", revoked[0].TokenID)
	})
}

// Optional scopes are asked for with the required ones; one the person does
// not hold (the authority clipped it) is not a refusal, a missing required
// one still is.
func TestCreateReliantToken_OptionalScopesAreAskedForNotRequired(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	manifest := strings.Replace(rcloudManifest, "reliant_token: { scopes: [vuln:read] }",
		"reliant_token: { scopes: [vuln:read], optional_scopes: [deploy:read, tests:read] }", 1)
	providers, err := connections.ProvidersFromCatalog(testManifests(t, manifest), nil)
	require.NoError(t, err)
	mint := func(granted ...string) *connections.MockTokenMinter {
		return &connections.MockTokenMinter{
			MintForUserFunc: func(context.Context, accesstokenclient.MintRequest) (accesstokenclient.Minted, error) {
				return accesstokenclient.Minted{TokenID: "tok-" + strings.Join(granted, "+"), Plaintext: "rlat_z", Scopes: granted}, nil
			},
			RevokeForUserFunc: func(context.Context, string, string) error { return nil },
		}
	}
	svcWith := func(m *connections.MockTokenMinter) *connections.Service {
		return connections.NewService(e.store, e.vault, providers, connections.NewTokenSource(e.store, e.vault, providers, nil), nil, nil).
			WithTokenMinter(m, rcloudAuthority)
	}

	clipped := mint("vuln:read") // holds none of the optional ones
	_, err = svcWith(clipped).CreateReliantToken(ctx, connections.CreateReliantTokenParams{UserID: "alice", IntegrationID: "rcloud", Name: "events"})
	require.NoError(t, err)
	calls := clipped.MintForUserCalls()
	require.Len(t, calls, 1)
	asked := make([]string, 0, len(calls[0].Req.Scopes))
	for _, s := range calls[0].Req.Scopes {
		asked = append(asked, string(s))
	}
	require.Equal(t, []string{"vuln:read", "deploy:read", "tests:read"}, asked)
	require.Empty(t, clipped.RevokeForUserCalls())

	missingRequired := mint("deploy:read", "tests:read")
	_, err = svcWith(missingRequired).CreateReliantToken(ctx, connections.CreateReliantTokenParams{UserID: "bob", IntegrationID: "rcloud", Name: "events"})
	require.Equal(t, connections.CodePermissionDenied, connections.CodeOf(err))
	require.Contains(t, err.Error(), "vuln:read")
	require.NotContains(t, err.Error(), "deploy:read")
	require.Len(t, missingRequired.RevokeForUserCalls(), 1)
}

// Binding compatibility is checked before minting, not left to permission
// clipping: a person may hold deploy:read, but it cannot ride an env token.
func TestCreateReliantToken_OptionalScopesRespectTheEnvironmentBinding(t *testing.T) {
	for _, missingRequired := range []bool{false, true} {
		t.Run(map[bool]string{false: "required granted", true: "required clipped"}[missingRequired], func(t *testing.T) {
			e := newEnv(t)
			manifest := strings.Replace(rcloudManifest, "reliant_token: { scopes: [vuln:read] }",
				"reliant_token: { scopes: [vuln:read], optional_scopes: [events:read, deploy:read, tests:read, billing:read, obs:read] }", 1)
			providers, err := connections.ProvidersFromCatalog(testManifests(t, manifest), nil)
			require.NoError(t, err)
			minter := &connections.MockTokenMinter{
				MintForUserFunc: func(_ context.Context, req accesstokenclient.MintRequest) (accesstokenclient.Minted, error) {
					require.Equal(t, &fat.Resource{Kind: fat.ResourceEnvironment, ID: "env-prod"}, req.Resource)
					// events:read may bind to one environment, so an env
					// token reads that environment's platform events by it.
					require.Equal(t, []fat.Scope{fat.ScopeVulnRead, fat.ScopeEventsRead, fat.ScopeTestsRead, fat.ScopeObsRead}, req.Scopes)
					grant := fat.Grant{
						OrgID: "org-alice", Name: req.Name, ActingUserID: req.UserID,
						Scopes: fat.SetOf(req.Scopes...), Resource: req.Resource,
					}
					require.NoError(t, grant.Validate(time.Now()), "the requested grant must pass the pinned forge validator before clipping")
					granted := grant.Scopes.Strings()
					if missingRequired {
						granted = []string{"tests:read", "obs:read"}
					}
					return accesstokenclient.Minted{TokenID: "tok-bound", Plaintext: "rlat_bound", Scopes: granted}, nil
				},
				RevokeForUserFunc: func(context.Context, string, string) error { return nil },
			}
			svc := connections.NewService(e.store, e.vault, providers, connections.NewTokenSource(e.store, e.vault, providers, nil), nil, nil).
				WithTokenMinter(minter, rcloudAuthority)
			conn, err := svc.CreateReliantToken(context.Background(), connections.CreateReliantTokenParams{
				UserID: "alice", IntegrationID: "rcloud", Name: "prod findings", EnvironmentID: " env-prod ",
			})
			require.Len(t, minter.MintForUserCalls(), 1)
			if missingRequired {
				require.Equal(t, connections.CodePermissionDenied, connections.CodeOf(err))
				require.Contains(t, err.Error(), "vuln:read")
				require.Len(t, minter.RevokeForUserCalls(), 1)
				require.Nil(t, conn)
			} else {
				require.NoError(t, err)
				require.NotNil(t, conn.MintedTokenID)
				require.Empty(t, minter.RevokeForUserCalls())
			}
		})
	}
}

// A failed revoke never blocks the delete: a person can always remove a
// credential, and the token stays in their access tokens to revoke there.
func TestDelete_SucceedsWhenTheRevokeFails(t *testing.T) {
	minter := &connections.MockTokenMinter{
		MintForUserFunc: func(context.Context, accesstokenclient.MintRequest) (accesstokenclient.Minted, error) {
			return accesstokenclient.Minted{TokenID: "tok-1", Plaintext: "rlat_y", Scopes: []string{"vuln:read"}}, nil
		},
		RevokeForUserFunc: func(context.Context, string, string) error { return errors.New("control plane down") },
	}
	e := newReliantTokenEnv(t, minter)
	ctx := context.Background()
	conn, err := e.svc.CreateReliantToken(ctx, connections.CreateReliantTokenParams{UserID: "alice", IntegrationID: "rcloud", Name: "feed"})
	require.NoError(t, err)
	require.NoError(t, e.svc.Delete(ctx, "alice", conn.ID))
	require.Len(t, minter.RevokeForUserCalls(), 1)
	_, err = e.svc.Get(ctx, "alice", conn.ID)
	require.ErrorIs(t, err, connections.ErrNotFound)
}

// The catalog offers the one-click path only where it works.
func TestListIntegrations_ReliantTokenOnlyWithAMinter(t *testing.T) {
	require.True(t, rcloudMethod(t, newReliantTokenEnv(t, &connections.MockTokenMinter{}).svc).ReliantMints)
	require.False(t, rcloudMethod(t, newReliantTokenEnv(t, nil).svc).ReliantMints)
}

// rcloudMethod is rcloud's one auth method as svc lists it.
func rcloudMethod(t *testing.T, svc *connections.Service) connections.MethodStatus {
	t.Helper()
	for _, in := range svc.ListIntegrations() {
		if in.ID == "rcloud" {
			require.Len(t, in.Methods, 1)
			return in.Methods[0]
		}
	}
	t.Fatal("rcloud is not listed")
	return connections.MethodStatus{}
}
