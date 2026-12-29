// Copyright (c) 2025 Reliant Labs
package connector

import (
	"context"
	"errors"
	"testing"
	"time"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/connectorgrant"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
	"github.com/reliant-labs/reliant/internal/wirecheck"
)

// stubStore is an in-memory grant store. The SQL store has its own Postgres
// integration tests; these cover the service's validation and scoping.
type stubStore struct {
	created []*connectorgrant.Grant
	byUser  map[string][]*connectorgrant.Grant
	audit   []*connectorgrant.AuditRecord

	bindings map[string]*connectorgrant.ClientBinding

	revokedUser string
	revokedID   string
	revokeOK    bool
}

func newStubStore() *stubStore {
	return &stubStore{
		byUser:   map[string][]*connectorgrant.Grant{},
		bindings: map[string]*connectorgrant.ClientBinding{},
	}
}

func (s *stubStore) CreateGrant(_ context.Context, g *connectorgrant.Grant) error {
	s.created = append(s.created, g)
	s.byUser[g.UserID] = append(s.byUser[g.UserID], g)
	return nil
}

func (s *stubStore) SetTokenPrefix(_ context.Context, id, prefix string) error {
	for _, g := range s.created {
		if g.ID == id {
			g.TokenPrefix = prefix
		}
	}
	return nil
}

func (s *stubStore) ListGrantsByUser(_ context.Context, userID string) ([]*connectorgrant.Grant, error) {
	return s.byUser[userID], nil
}

func (s *stubStore) GetGrant(context.Context, string, string) (*connectorgrant.Grant, error) {
	return nil, connectorgrant.ErrNotFound
}

func (s *stubStore) RevokeGrant(_ context.Context, userID, id string) (bool, error) {
	s.revokedUser, s.revokedID = userID, id
	return s.revokeOK, nil
}

func (s *stubStore) PutBinding(_ context.Context, b *connectorgrant.ClientBinding) error {
	if s.bindings == nil {
		s.bindings = map[string]*connectorgrant.ClientBinding{}
	}
	s.bindings[b.UserID+"|"+b.ClientID] = b
	return nil
}

func (s *stubStore) DeleteBinding(_ context.Context, userID, clientID string) (bool, error) {
	key := userID + "|" + clientID
	_, existed := s.bindings[key]
	delete(s.bindings, key)
	return existed, nil
}

func (s *stubStore) ListBindingsByUser(_ context.Context, userID string) ([]*connectorgrant.ClientBinding, error) {
	var out []*connectorgrant.ClientBinding
	for _, b := range s.bindings {
		if b.UserID == userID {
			out = append(out, b)
		}
	}
	return out, nil
}

func (s *stubStore) ListAuditByUser(context.Context, string, int) ([]*connectorgrant.AuditRecord, error) {
	return s.audit, nil
}

func (s *stubStore) ListAuditByGrant(context.Context, string, string, int) ([]*connectorgrant.AuditRecord, error) {
	return s.audit, nil
}

// newConnectorService builds the service over the given store, authority and
// public URL through the generated harness.
func newConnectorService(t *testing.T, store GrantStore, tokens TokenAuthority, publicURL string) *Service {
	return NewTestConnector(t, WithConnectorDeps(Deps{Grants: store, Tokens: tokens, Integrations: &configv1.IntegrationsConfig{PublicUrl: publicURL}}))
}

// connectorCtx returns a context authenticated as userID. Distinct from the
// package's authedCtx helper because these tests need several users to verify
// that connectors are scoped to their owner.
func connectorCtx(userID string) context.Context {
	return context.WithValue(context.Background(), auth.UserIDContextKey, userID)
}

func validCreateRequest() *reliantv1.CreateConnectorRequest {
	return &reliantv1.CreateConnectorRequest{
		DaemonId:     "daemon-1",
		Name:         "ChatGPT on my phone",
		AllowedTools: []string{"read_file", "search"},
		PathRoot:     "/workspace",
		ExecMode:     reliantv1.ConnectorExecMode_CONNECTOR_EXEC_MODE_DENY,
	}
}

func TestCreateConnectorReturnsCredentialOnce(t *testing.T) {
	store := newStubStore()
	authority := tokenauthority.NewMemory()
	svc := newConnectorService(t, store, authority, "https://api.example.com")

	res, err := svc.CreateConnector(connectorCtx("user-1"), connect.NewRequest(validCreateRequest()))
	require.NoError(t, err)

	require.True(t, fat.HasFormat(res.Msg.GetCredential()), "connector credential must be an rlat_ access token")
	require.Equal(t, "https://api.example.com/mcp", res.Msg.GetMcpUrl())

	// The grant row holds no credential; the credential lives in the token
	// authority, bound to this grant, with mcp:connector only.
	require.Len(t, store.created, 1)
	stored := store.created[0]
	p, err := authority.Introspect(context.Background(), res.Msg.GetCredential())
	require.NoError(t, err)
	require.Equal(t, "user-1", p.ActingUserID)
	require.True(t, p.Scopes.Permits(fat.ScopeMCPConnector))
	require.False(t, p.Scopes.Permits(fat.ScopeReliantAPI))
	require.Equal(t, &fat.Resource{Kind: fat.ResourceConnector, ID: stored.ID}, p.Resource)

	// The listed form carries the prefix but no credential material.
	require.Equal(t, stored.TokenPrefix, res.Msg.GetConnector().GetTokenPrefix())
	require.Equal(t, "user-1", stored.UserID)
}

// A connector whose credential is refused is revoked again, whatever the
// reason. The person reads only a refusal that is theirs to act on.
func TestCreateConnectorCredentialRefused(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want wirecheck.Want
	}{
		{"no email", &accesstokenclient.RPCError{Code: "failed_precondition", Message: "Add an email address.", Reason: errreason.AccountRequired},
			wirecheck.Want{Code: connect.CodeFailedPrecondition, Message: "Add an email address.", Reason: errreason.AccountRequired}},
		{"another precondition", &accesstokenclient.RPCError{Code: "failed_precondition", Message: "closed", Reason: "org_closed"},
			wirecheck.Want{Code: connect.CodeInternal, Message: "failed to create connector"}},
		{"an outage", errors.New("control plane down"),
			wirecheck.Want{Code: connect.CodeInternal, Message: "failed to create connector"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tokens := &StubTokens{MintForUserFunc: func(context.Context, tokenauthority.MintRequest) (tokenauthority.Minted, error) {
				return tokenauthority.Minted{}, tc.err
			}}
			create := func(store *stubStore) error {
				_, err := newConnectorService(t, store, tokens, "").CreateConnector(connectorCtx("user-1"), connect.NewRequest(validCreateRequest()))
				return err
			}
			consent := func(store *stubStore) error {
				_, err := newConnectorService(t, store, tokens, "").AuthorizeClient(connectorCtx("user-1"),
					connect.NewRequest(&reliantv1.AuthorizeClientRequest{ClientId: "c", NewConnector: validCreateRequest()}))
				return err
			}
			for _, call := range []func(*stubStore) error{create, consent} {
				store := newStubStore()
				wirecheck.Assert(t, call(store), tc.want)
				require.Len(t, store.created, 1)
				require.Equal(t, store.created[0].ID, store.revokedID)
				require.Empty(t, store.bindings)
			}
		})
	}
}

func TestCreateConnectorRequiresAuth(t *testing.T) {
	svc := newConnectorService(t, newStubStore(), tokenauthority.NewMemory(), "")

	_, err := svc.CreateConnector(context.Background(), connect.NewRequest(validCreateRequest()))
	require.Error(t, err)
	require.Equal(t, connect.CodeUnauthenticated, svcerr.Code(err))
}

func TestCreateConnectorValidation(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*reliantv1.CreateConnectorRequest)
		reason string
	}{
		{
			name:   "no daemon binding",
			mutate: func(r *reliantv1.CreateConnectorRequest) { r.DaemonId = "" },
			reason: "a connector must name exactly one workspace",
		},
		{
			name:   "no tools",
			mutate: func(r *reliantv1.CreateConnectorRequest) { r.AllowedTools = nil },
			reason: "an empty tool list must not mean everything",
		},
		{
			name:   "unknown tool",
			mutate: func(r *reliantv1.CreateConnectorRequest) { r.AllowedTools = []string{"read_file", "rm_rf"} },
			reason: "silently dropping an unknown tool would create a quietly narrower grant",
		},
		{
			name:   "no path root",
			mutate: func(r *reliantv1.CreateConnectorRequest) { r.PathRoot = "" },
			reason: "an empty root must not mean unrestricted",
		},
		{
			name:   "relative path root",
			mutate: func(r *reliantv1.CreateConnectorRequest) { r.PathRoot = "workspace" },
			reason: "a relative root resolves against an unpredictable working directory",
		},
		{
			name:   "glob path root",
			mutate: func(r *reliantv1.CreateConnectorRequest) { r.PathRoot = "*" },
			reason: "the root is a prefix, not a pattern — \"*\" would otherwise look like a way to grant everything",
		},
		{
			name: "allowlist mode with no commands",
			mutate: func(r *reliantv1.CreateConnectorRequest) {
				r.AllowedTools = []string{"run_command"}
				r.ExecMode = reliantv1.ConnectorExecMode_CONNECTOR_EXEC_MODE_ALLOWLIST
				r.ExecAllowlist = nil
			},
			reason: "allowlist mode with no entries denies everything while claiming to permit something",
		},
		{
			name: "shell tool without exec mode",
			mutate: func(r *reliantv1.CreateConnectorRequest) {
				r.AllowedTools = []string{"read_file", "run_command"}
				r.ExecMode = reliantv1.ConnectorExecMode_CONNECTOR_EXEC_MODE_DENY
			},
			reason: "granting a shell tool while denying exec would refuse every call to it",
		},
		{
			name: "expiry in the past",
			mutate: func(r *reliantv1.CreateConnectorRequest) {
				past := time.Now().Add(-time.Hour).Format(time.RFC3339)
				r.ExpiresAt = &past
			},
			reason: "a grant that is born expired is a configuration mistake",
		},
		{
			name: "malformed expiry",
			mutate: func(r *reliantv1.CreateConnectorRequest) {
				bad := "next tuesday"
				r.ExpiresAt = &bad
			},
			reason: "an unparseable expiry must not silently become no expiry",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newStubStore()
			svc := newConnectorService(t, store, tokenauthority.NewMemory(), "")

			req := validCreateRequest()
			tc.mutate(req)

			_, err := svc.CreateConnector(connectorCtx("user-1"), connect.NewRequest(req))
			require.Error(t, err, tc.reason)
			require.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
			require.Empty(t, store.created, "an invalid request must not persist a grant")
		})
	}
}

func TestCreateConnectorAcceptsShellWithAllowlist(t *testing.T) {
	store := newStubStore()
	svc := newConnectorService(t, store, tokenauthority.NewMemory(), "")

	req := validCreateRequest()
	req.AllowedTools = []string{"read_file", "run_command"}
	req.ExecMode = reliantv1.ConnectorExecMode_CONNECTOR_EXEC_MODE_ALLOWLIST
	req.ExecAllowlist = []string{"git", "go", "git"}

	_, err := svc.CreateConnector(connectorCtx("user-1"), connect.NewRequest(req))
	require.NoError(t, err)

	require.Len(t, store.created, 1)
	require.Equal(t, connectorgrant.ExecAllowlist, store.created[0].ExecMode)
	// Duplicates are collapsed rather than stored twice.
	require.ElementsMatch(t, []string{"git", "go"}, store.created[0].ExecAllowlist)
}

// TestCreateConnectorDropsAllowlistWhenUnused keeps stored grants honest: an
// allowlist that does not apply should not sit in the record implying it does.
func TestCreateConnectorDropsAllowlistWhenUnused(t *testing.T) {
	store := newStubStore()
	svc := newConnectorService(t, store, tokenauthority.NewMemory(), "")

	req := validCreateRequest()
	req.ExecMode = reliantv1.ConnectorExecMode_CONNECTOR_EXEC_MODE_DENY
	req.ExecAllowlist = []string{"git"}

	_, err := svc.CreateConnector(connectorCtx("user-1"), connect.NewRequest(req))
	require.NoError(t, err)
	require.Empty(t, store.created[0].ExecAllowlist)
}

func TestUnspecifiedExecModeDeniesShell(t *testing.T) {
	store := newStubStore()
	svc := newConnectorService(t, store, tokenauthority.NewMemory(), "")

	req := validCreateRequest()
	req.ExecMode = reliantv1.ConnectorExecMode_CONNECTOR_EXEC_MODE_UNSPECIFIED

	_, err := svc.CreateConnector(connectorCtx("user-1"), connect.NewRequest(req))
	require.NoError(t, err)
	require.Equal(t, connectorgrant.ExecDeny, store.created[0].ExecMode,
		"an unset exec mode must resolve to deny, not to unrestricted")
}

func TestRevokeConnectorIsScopedToCaller(t *testing.T) {
	store := newStubStore()
	store.revokeOK = true
	svc := newConnectorService(t, store, tokenauthority.NewMemory(), "")

	res, err := svc.RevokeConnector(connectorCtx("user-1"),
		connect.NewRequest(&reliantv1.RevokeConnectorRequest{Id: "grant-9"}))
	require.NoError(t, err)
	require.True(t, res.Msg.GetRevoked())

	// The caller's id must reach the store, so one user cannot revoke
	// another's connector by guessing an id.
	require.Equal(t, "user-1", store.revokedUser)
	require.Equal(t, "grant-9", store.revokedID)
}

// Revoking a connector kills its credential at the authority, not only the
// grant row: no live token may outlive the policy it was minted for.
func TestRevokeConnectorRevokesCredential(t *testing.T) {
	store := newStubStore()
	store.revokeOK = true
	authority := tokenauthority.NewMemory()
	svc := newConnectorService(t, store, authority, "")

	created, err := svc.CreateConnector(connectorCtx("user-1"), connect.NewRequest(validCreateRequest()))
	require.NoError(t, err)
	raw := created.Msg.GetCredential()
	_, err = authority.Introspect(context.Background(), raw)
	require.NoError(t, err)

	_, err = svc.RevokeConnector(connectorCtx("user-1"),
		connect.NewRequest(&reliantv1.RevokeConnectorRequest{Id: store.created[0].ID}))
	require.NoError(t, err)
	_, err = authority.Introspect(context.Background(), raw)
	require.ErrorIs(t, err, tokenauthority.ErrInactive)
}

func TestRevokeConnectorRequiresID(t *testing.T) {
	svc := newConnectorService(t, newStubStore(), tokenauthority.NewMemory(), "")

	_, err := svc.RevokeConnector(connectorCtx("user-1"),
		connect.NewRequest(&reliantv1.RevokeConnectorRequest{}))
	require.Error(t, err)
	require.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
}

func TestListConnectorsExcludesCredentials(t *testing.T) {
	store := newStubStore()
	svc := newConnectorService(t, store, tokenauthority.NewMemory(), "")

	_, err := svc.CreateConnector(connectorCtx("user-1"), connect.NewRequest(validCreateRequest()))
	require.NoError(t, err)

	res, err := svc.ListConnectors(connectorCtx("user-1"), connect.NewRequest(&reliantv1.ListConnectorsRequest{}))
	require.NoError(t, err)
	require.Len(t, res.Msg.GetConnectors(), 1)

	c := res.Msg.GetConnectors()[0]
	require.NotEmpty(t, c.GetTokenPrefix())
	require.Equal(t, "/workspace", c.GetPathRoot())
	require.ElementsMatch(t, []string{"read_file", "search"}, c.GetAllowedTools())

	// Another user sees nothing.
	other, err := svc.ListConnectors(connectorCtx("user-2"), connect.NewRequest(&reliantv1.ListConnectorsRequest{}))
	require.NoError(t, err)
	require.Empty(t, other.Msg.GetConnectors())
}

func TestListAvailableToolsDescribesCatalog(t *testing.T) {
	svc := newConnectorService(t, newStubStore(), tokenauthority.NewMemory(), "")

	res, err := svc.ListAvailableTools(connectorCtx("user-1"),
		connect.NewRequest(&reliantv1.ListAvailableToolsRequest{}))
	require.NoError(t, err)
	require.NotEmpty(t, res.Msg.GetTools())

	byName := map[string]*reliantv1.ConnectorTool{}
	for _, tool := range res.Msg.GetTools() {
		require.NotEmpty(t, tool.GetDescription(), "tool %q needs a description for the consent UI", tool.GetName())
		byName[tool.GetName()] = tool
	}

	require.False(t, byName["read_file"].GetMutating())
	require.True(t, byName["write_file"].GetMutating())
	require.True(t, byName["run_command"].GetNeedsExec())
}

// TestMCPURLWithoutPublicURL: a guessed hostname pasted into ChatGPT fails in
// a way that is very hard to diagnose from a phone, so return the path alone.
func TestMCPURLWithoutPublicURL(t *testing.T) {
	svc := newConnectorService(t, newStubStore(), tokenauthority.NewMemory(), "")

	res, err := svc.CreateConnector(connectorCtx("user-1"), connect.NewRequest(validCreateRequest()))
	require.NoError(t, err)
	require.Equal(t, "/mcp", res.Msg.GetMcpUrl())
}

func TestMCPURLTrimsTrailingSlash(t *testing.T) {
	svc := newConnectorService(t, newStubStore(), tokenauthority.NewMemory(), "https://api.example.com/")

	res, err := svc.CreateConnector(connectorCtx("user-1"), connect.NewRequest(validCreateRequest()))
	require.NoError(t, err)
	require.Equal(t, "https://api.example.com/mcp", res.Msg.GetMcpUrl())
}

// TestAuthorizeClientUnknownConnectorIsNotFound: a guessed or someone else's
// connector id binds nothing (the store scopes the lookup by user).
func TestAuthorizeClientUnknownConnectorIsNotFound(t *testing.T) {
	store := newStubStore()
	svc := newConnectorService(t, store, tokenauthority.NewMemory(), "")

	_, err := svc.AuthorizeClient(connectorCtx("user-1"), connect.NewRequest(&reliantv1.AuthorizeClientRequest{
		ClientId: "chatgpt", ConnectorId: ptr.Of("someone-elses"),
	}))
	require.Equal(t, connect.CodeNotFound, svcerr.Code(err))
	require.Empty(t, store.bindings, "nothing is bound to an unknown connector")
}

// TestClientConsentRoundTrip: consenting through a new connector binds the
// client to it and returns its credential once; the binding is listed and
// revocable by its owner only.
func TestClientConsentRoundTrip(t *testing.T) {
	store := newStubStore()
	svc := newConnectorService(t, store, tokenauthority.NewMemory(), "")
	owner, other := connectorCtx("user-1"), connectorCtx("user-2")

	authorized, err := svc.AuthorizeClient(owner, connect.NewRequest(&reliantv1.AuthorizeClientRequest{
		ClientId: "chatgpt", ClientName: "ChatGPT", NewConnector: validCreateRequest(),
	}))
	require.NoError(t, err)
	require.NotEmpty(t, authorized.Msg.GetCredential(), "a new connector's credential is returned at consent")
	require.Len(t, store.created, 1)

	listed, err := svc.ListAuthorizedClients(owner, connect.NewRequest(&reliantv1.ListAuthorizedClientsRequest{}))
	require.NoError(t, err)
	require.Len(t, listed.Msg.GetClients(), 1)
	require.Equal(t, "ChatGPT on my phone", listed.Msg.GetClients()[0].GetConnectorName())

	listed, err = svc.ListAuthorizedClients(other, connect.NewRequest(&reliantv1.ListAuthorizedClientsRequest{}))
	require.NoError(t, err)
	require.Empty(t, listed.Msg.GetClients(), "another user sees no one else's clients")

	revoked, err := svc.RevokeClientAuthorization(other, connect.NewRequest(&reliantv1.RevokeClientAuthorizationRequest{ClientId: "chatgpt"}))
	require.NoError(t, err)
	require.False(t, revoked.Msg.GetRevoked(), "another user cannot disconnect the client")

	revoked, err = svc.RevokeClientAuthorization(owner, connect.NewRequest(&reliantv1.RevokeClientAuthorizationRequest{ClientId: "chatgpt"}))
	require.NoError(t, err)
	require.True(t, revoked.Msg.GetRevoked())

	listed, err = svc.ListAuthorizedClients(owner, connect.NewRequest(&reliantv1.ListAuthorizedClientsRequest{}))
	require.NoError(t, err)
	require.Empty(t, listed.Msg.GetClients())
}

// A Reliant Cloud connector names an org (and optionally projects) and forge
// tools; it gets no credential (it acts only as its signed-in person) and
// points at /forge/mcp.
func TestCreateForgeConnector(t *testing.T) {
	store := newStubStore()
	tokens := tokenauthority.NewMemory()
	svc := newConnectorService(t, store, tokens, "https://api.example.com")

	resp, err := svc.CreateConnector(connectorCtx("user-1"), connect.NewRequest(&reliantv1.CreateConnectorRequest{
		Kind: reliantv1.ConnectorKind_CONNECTOR_KIND_FORGE, OrgId: "org-1", ProjectNames: []string{"shop", "shop"},
		AllowedTools: []string{"obs_status", "obs_init"},
	}))
	require.NoError(t, err)
	require.Empty(t, resp.Msg.GetCredential(), "a forge connector has no credential")
	require.Equal(t, "https://api.example.com/forge/mcp", resp.Msg.GetMcpUrl())
	c := resp.Msg.GetConnector()
	require.Equal(t, reliantv1.ConnectorKind_CONNECTOR_KIND_FORGE, c.GetKind())
	require.Equal(t, "org-1", c.GetOrgId())
	require.Equal(t, []string{"shop"}, c.GetProjectNames())
	require.Equal(t, "Reliant Cloud", c.GetName(), "an unnamed forge connector takes the product's name")

	for name, req := range map[string]*reliantv1.CreateConnectorRequest{
		"no org":         {Kind: reliantv1.ConnectorKind_CONNECTOR_KIND_FORGE, AllowedTools: []string{"obs_status"}},
		"workspace tool": {Kind: reliantv1.ConnectorKind_CONNECTOR_KIND_FORGE, OrgId: "org-1", AllowedTools: []string{"read_file"}},
		"a daemon":       {Kind: reliantv1.ConnectorKind_CONNECTOR_KIND_FORGE, OrgId: "org-1", DaemonId: "d-1", AllowedTools: []string{"obs_status"}},
		"bad project":    {Kind: reliantv1.ConnectorKind_CONNECTOR_KIND_FORGE, OrgId: "org-1", ProjectNames: []string{"Shop!"}, AllowedTools: []string{"obs_status"}},
		"workspace org":  {DaemonId: "d-1", PathRoot: "/", OrgId: "org-1", AllowedTools: []string{"read_file"}},
	} {
		_, err := svc.CreateConnector(connectorCtx("user-1"), connect.NewRequest(req))
		require.Error(t, err, name)
	}
}

// A client's forge binding is stored under its namespaced id, beside (not
// over) its workspace binding.
func TestAuthorizeClientNamespacesForgeBinding(t *testing.T) {
	store := newStubStore()
	svc := newConnectorService(t, store, tokenauthority.NewMemory(), "")
	_, err := svc.AuthorizeClient(connectorCtx("user-1"), connect.NewRequest(&reliantv1.AuthorizeClientRequest{
		ClientId: "claude",
		NewConnector: &reliantv1.CreateConnectorRequest{
			Kind: reliantv1.ConnectorKind_CONNECTOR_KIND_FORGE, OrgId: "org-1", AllowedTools: []string{"obs_status"},
		},
	}))
	require.NoError(t, err)
	var ids []string
	for _, b := range store.bindings {
		ids = append(ids, b.ClientID)
	}
	require.Equal(t, []string{"forge:claude"}, ids)
}
