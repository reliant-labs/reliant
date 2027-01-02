// Copyright (c) 2025 Reliant Labs
package connection

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/crypto"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	ormstore "github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/vault"
)

// responseFieldAllowList is every field any ConnectionService response (and
// everything reachable from one) may carry. It is an ALLOW-list: adding a field
// to a response fails this test until a human reads the name and adds it here,
// which is the moment to ask "could this carry a secret?". Nothing here can.
var responseFieldAllowList = map[string]bool{
	"reliant.v1.ListIntegrationsResponse.integrations":    true,
	"reliant.v1.Integration.id":                           true,
	"reliant.v1.Integration.display_name":                 true,
	"reliant.v1.Integration.methods":                      true,
	"reliant.v1.Integration.connection_params":            true,
	"reliant.v1.Integration.org_policy":                   true,
	"reliant.v1.Integration.connects_through":             true,
	"reliant.v1.Integration.required_scopes":              true,
	"reliant.v1.IntegrationOrgPolicy.allowed":             true,
	"reliant.v1.IntegrationOrgPolicy.enforced":            true,
	"reliant.v1.IntegrationOrgPolicy.policy_version":      true,
	"reliant.v1.IntegrationAuthMethod.kind":               true,
	"reliant.v1.IntegrationAuthMethod.available":          true,
	"reliant.v1.IntegrationAuthMethod.unavailable_reason": true,
	// Form labels ("api_key" -> "API key"): catalog text, never a value.
	"reliant.v1.IntegrationAuthMethod.field_labels":       true,
	"reliant.v1.IntegrationConnectionParam.name":          true,
	"reliant.v1.IntegrationConnectionParam.display_name":  true,
	"reliant.v1.IntegrationConnectionParam.description":   true,
	"reliant.v1.IntegrationConnectionParam.pattern":       true,
	"reliant.v1.IntegrationConnectionParam.default_value": true,
	"reliant.v1.IntegrationConnectionParam.required":      true,

	// Whether Reliant can mint an api_key itself: a flag, never the key.
	"reliant.v1.IntegrationAuthMethod.reliant_mints": true,
	// The connection's metadata, as CreateApiKeyConnection's: the minted
	// token is sealed server-side and never returned.
	"reliant.v1.CreateReliantTokenConnectionResponse.connection": true,

	"reliant.v1.ListConnectionsResponse.connections":       true,
	"reliant.v1.GetConnectionResponse.connection":          true,
	"reliant.v1.CreateApiKeyConnectionResponse.connection": true,
	"reliant.v1.CompleteOAuthResponse.connection":          true,
	"reliant.v1.CompleteOAuthResponse.redirect_after":      true,
	"reliant.v1.RenameConnectionResponse.connection":       true,
	"reliant.v1.SetDefaultConnectionResponse.connection":   true,
	"reliant.v1.StartOAuthResponse.authorize_url":          true, // a provider URL carrying a one-time state; never a credential
	"reliant.v1.TestConnectionResponse.ok":                 true,
	"reliant.v1.TestConnectionResponse.probed":             true,
	"reliant.v1.TestConnectionResponse.account_label":      true,
	"reliant.v1.TestConnectionResponse.error_class":        true,
	"reliant.v1.ListConnectionEventsResponse.events":       true,
	"reliant.v1.ConnectionEvent.id":                        true,
	"reliant.v1.ConnectionEvent.connection_id":             true,
	"reliant.v1.ConnectionEvent.kind":                      true,
	"reliant.v1.ConnectionEvent.run_id":                    true,
	"reliant.v1.ConnectionEvent.node_id":                   true,
	"reliant.v1.ConnectionEvent.tool_call_id":              true,
	"reliant.v1.ConnectionEvent.actor":                     true,
	"reliant.v1.ConnectionEvent.at":                        true,
	"reliant.v1.ConnectionEvent.user_id":                   true,
	"reliant.v1.Connection.id":                             true,
	"reliant.v1.Connection.integration_id":                 true,
	"reliant.v1.Connection.auth_kind":                      true,
	"reliant.v1.Connection.name":                           true,
	"reliant.v1.Connection.account_label":                  true,
	"reliant.v1.Connection.external_account_id":            true,
	"reliant.v1.Connection.scopes":                         true,
	"reliant.v1.Connection.status":                         true,
	"reliant.v1.Connection.status_reason":                  true,
	"reliant.v1.Connection.is_default":                     true,
	"reliant.v1.Connection.access_expires_at":              true,
	"reliant.v1.Connection.last_used_at":                   true,
	"reliant.v1.Connection.created_at":                     true,
	"reliant.v1.Connection.updated_at":                     true,
	// A chat's id and title, only to a caller who may open the chat, and two
	// flags.
	"reliant.v1.ConnectionEvent.chat_id":        true,
	"reliant.v1.ConnectionEvent.chat_title":     true,
	"reliant.v1.ConnectionEvent.chat_hidden":    true,
	"reliant.v1.ConnectionEvent.person_deleted": true,
	// Non-secret by declaration: the manifest loader refuses a connection
	// param whose name reads like a credential, and a secret goes in
	// connection_secrets through CreateApiKeyConnectionRequest.fields.
	"reliant.v1.Connection.params": true,
	// A provider's public id for a person (a Slack user id, a GitHub login,
	// an email address), never a credential: it is what their events carry
	// in the clear as trigger.sender.id.
	"reliant.v1.Connection.sender_id": true,
	// Who owns the connection (a person or an org) and which org: ids.
	"reliant.v1.Connection.owner_kind": true,
	"reliant.v1.Connection.org_id":     true,
	// Host-pinned connections, who may use them, and the audit of their use:
	// ids, hosts, timestamps, enums, workflow identities and digests.
	// PreviewWorkflowDigestResponse.yaml is a workflow's definition as
	// written, which can hold whatever its author put there, a pasted
	// credential included: unlike the rest of this list it is not safe by
	// construction. It is allowed only because a preview shows a workflow the
	// caller can already read, so it must never be served for one they
	// cannot. PresetDigestEntry.yaml is the same, a project preset as
	// written, and is served only to a caller who can read the project whose
	// catalog holds it (connectiongrants mayReadCatalog). next_page_token is an opaque cursor over a list, never a
	// credential.
	"google.protobuf.Timestamp.seconds":                                  true,
	"google.protobuf.Timestamp.nanos":                                    true,
	"reliant.v1.Connection.access_mode":                                  true,
	"reliant.v1.Connection.allowed_hosts":                                true,
	"reliant.v1.ConnectionEvent.grant_id":                                true,
	"reliant.v1.ConnectionEvent.host":                                    true,
	"reliant.v1.ConnectionEvent.http_status":                             true,
	"reliant.v1.ConnectionEvent.method":                                  true,
	"reliant.v1.ConnectionEvent.outcome":                                 true,
	"reliant.v1.ConnectionEvent.principal":                               true,
	"reliant.v1.ConnectionEvent.reason":                                  true,
	"reliant.v1.ConnectionGrant.attended_agent":                          true,
	"reliant.v1.ConnectionGrant.connection_id":                           true,
	"reliant.v1.ConnectionGrant.created_at":                              true,
	"reliant.v1.ConnectionGrant.granted_by":                              true,
	"reliant.v1.ConnectionGrant.id":                                      true,
	"reliant.v1.ConnectionGrant.request_id":                              true,
	"reliant.v1.ConnectionGrant.revoked_at":                              true,
	"reliant.v1.ConnectionGrant.revoked_by":                              true,
	"reliant.v1.ConnectionGrant.workflow":                                true,
	"reliant.v1.ConnectionGrantRequest.connection_id":                    true,
	"reliant.v1.ConnectionGrantRequest.created_at":                       true,
	"reliant.v1.ConnectionGrantRequest.decided_at":                       true,
	"reliant.v1.ConnectionGrantRequest.decided_by":                       true,
	"reliant.v1.ConnectionGrantRequest.id":                               true,
	"reliant.v1.ConnectionGrantRequest.requested_by":                     true,
	"reliant.v1.ConnectionGrantRequest.run_id":                           true,
	"reliant.v1.ConnectionGrantRequest.status":                           true,
	"reliant.v1.ConnectionGrantRequest.workflow":                         true,
	"reliant.v1.DecideConnectionGrantRequestResponse.grant":              true,
	"reliant.v1.DecideConnectionGrantRequestResponse.request":            true,
	"reliant.v1.GrantConnectionResponse.grant":                           true,
	"reliant.v1.Integration.requires_allowed_hosts":                      true,
	"reliant.v1.ListConnectionEventsResponse.next_page_token":            true,
	"reliant.v1.ListConnectionGrantRequestsResponse.next_page_token":     true,
	"reliant.v1.ListConnectionGrantRequestsResponse.requests":            true,
	"reliant.v1.ListConnectionGrantsResponse.grants":                     true,
	"reliant.v1.PreviewWorkflowDigestResponse.definition_digest":         true,
	"reliant.v1.PreviewWorkflowDigestResponse.digest_unavailable_reason": true,
	"reliant.v1.PreviewWorkflowDigestResponse.display_name":              true,
	"reliant.v1.PreviewWorkflowDigestResponse.references":                true,
	"reliant.v1.PreviewWorkflowDigestResponse.yaml":                      true,
	// The definitions the digest covers, as authored (the same caveat as yaml).
	"reliant.v1.PreviewWorkflowDigestResponse.definitions":     true,
	"reliant.v1.PreviewWorkflowDigestResponse.presets":         true,
	"reliant.v1.PreviewWorkflowDigestResponse.presets_covered": true,
	"reliant.v1.PresetDigestEntry.name":                        true,
	"reliant.v1.PresetDigestEntry.content_hash":                true,
	"reliant.v1.PresetDigestEntry.yaml":                        true,
	"reliant.v1.WorkflowDefinition.workflow_ref":               true,
	"reliant.v1.WorkflowDefinition.source":                     true,
	"reliant.v1.WorkflowDefinition.path":                       true,
	"reliant.v1.WorkflowDefinition.yaml":                       true,
	"reliant.v1.RequestConnectionGrantResponse.request":        true,
	"reliant.v1.RevokeConnectionGrantResponse.grant":           true,
	"reliant.v1.SetAttendedAgentAccessResponse.grant":          true,
	"reliant.v1.WorkflowConnectionReference.line":              true,
	"reliant.v1.WorkflowConnectionReference.may_name":          true,
	"reliant.v1.WorkflowConnectionReference.node_id":           true,
	"reliant.v1.WorkflowConnectionReference.node_kind":         true,
	"reliant.v1.WorkflowConnectionReference.url_hosts":         true,
	"reliant.v1.WorkflowConnectionReference.workflow_ref":      true,
	"reliant.v1.WorkflowPrincipal.definition_digest":           true,
	"reliant.v1.WorkflowPrincipal.display_name":                true,
	"reliant.v1.WorkflowPrincipal.path":                        true,
	"reliant.v1.WorkflowPrincipal.project_id":                  true,
	"reliant.v1.WorkflowPrincipal.source":                      true,
	"reliant.v1.WorkflowPrincipal.workflow_id":                 true,
}

func walkMessage(md protoreflect.MessageDescriptor, seen map[protoreflect.FullName]bool, visit func(protoreflect.FieldDescriptor)) {
	if seen[md.FullName()] {
		return
	}
	seen[md.FullName()] = true
	for i := 0; i < md.Fields().Len(); i++ {
		fd := md.Fields().Get(i)
		visit(fd)
		if fd.Message() != nil && !fd.IsMap() {
			walkMessage(fd.Message(), seen, visit)
		}
		if fd.IsMap() && fd.MapValue().Message() != nil {
			walkMessage(fd.MapValue().Message(), seen, visit)
		}
	}
}

func TestConnectionServiceResponsesCarryNoSecretFields(t *testing.T) {
	sd := reliantv1.File_reliant_v1_connection_proto.Services().ByName("ConnectionService")
	require.NotNil(t, sd)
	require.Greater(t, sd.Methods().Len(), 0)

	seenFields := map[string]bool{}
	for i := 0; i < sd.Methods().Len(); i++ {
		m := sd.Methods().Get(i)
		walkMessage(m.Output(), map[protoreflect.FullName]bool{}, func(fd protoreflect.FieldDescriptor) {
			name := string(fd.FullName())
			seenFields[name] = true
			require.True(t, responseFieldAllowList[name],
				"%s is a response field not on the allow-list: a ConnectionService response must never be able to carry a secret value. "+
					"If this field is safe, add it to responseFieldAllowList; if not, remove it.", name)
		})
	}
	// The allow-list must not rot: every entry has to still be a real field.
	for name := range responseFieldAllowList {
		require.True(t, seenFields[name], "allow-list entry %s no longer exists in any response", name)
	}
}

// Belt and braces under the allow-list: whatever the name, no response field may
// be of a type or name that smells like a credential.
func TestConnectionServiceResponsesHaveNoCredentialShapedFields(t *testing.T) {
	sd := reliantv1.File_reliant_v1_connection_proto.Services().ByName("ConnectionService")
	for i := 0; i < sd.Methods().Len(); i++ {
		walkMessage(sd.Methods().Get(i).Output(), map[protoreflect.FullName]bool{}, func(fd protoreflect.FieldDescriptor) {
			n := strings.ToLower(string(fd.Name()))
			if fd.FullName() == "reliant.v1.IntegrationAuthMethod.field_labels" {
				return // a label map; its keys name form fields, its values are text
			}
			for _, bad := range []string{"secret", "password", "api_key", "apikey", "ciphertext", "refresh", "client_secret", "private"} {
				require.NotContains(t, n, bad, "%s", fd.FullName())
			}
			if strings.Contains(n, "token") && !strings.HasSuffix(n, "page_token") { // a list cursor
				require.Contains(t, n, "none", "%s looks like a token field", fd.FullName())
			}
			require.NotEqual(t, protoreflect.BytesKind, fd.Kind(), "%s: a bytes field could hold ciphertext", fd.FullName())
		})
	}
}

// Of every request message, only CreateApiKeyConnectionRequest.fields and the
// OAuth completion's state/code carry a secret, and each is debug_redact so
// prototext and logging interceptors scrub it.
func TestConnectionServiceRequestSecretsAreDebugRedacted(t *testing.T) {
	want := map[string]bool{
		"reliant.v1.CreateApiKeyConnectionRequest.fields": false,
		"reliant.v1.CompleteOAuthRequest.state":           false,
		"reliant.v1.CompleteOAuthRequest.code":            false,
	}
	sd := reliantv1.File_reliant_v1_connection_proto.Services().ByName("ConnectionService")
	for i := 0; i < sd.Methods().Len(); i++ {
		walkMessage(sd.Methods().Get(i).Input(), map[protoreflect.FullName]bool{}, func(fd protoreflect.FieldDescriptor) {
			opts, _ := fd.Options().(*descriptorpb.FieldOptions)
			redacted := opts.GetDebugRedact()
			name := string(fd.FullName())
			if _, isSecret := want[name]; isSecret {
				want[name] = redacted
				return
			}
			require.False(t, redacted, "%s is redacted but not a known secret field; add it to this test deliberately", name)
		})
	}
	for name, redacted := range want {
		require.True(t, redacted, "%s must be debug_redact", name)
	}
}

// ---- handler behaviour over a real DB ----

type connectionFixture struct {
	svc  *Service
	raw  *sql.DB
	repo *db.TestDB
	// conns is the connections service svc serves, for a test that builds a
	// Service with more deps over the same store.
	conns *connections.Service
}

func newConnectionFixture(t *testing.T) *connectionFixture {
	t.Helper()
	return newConnectionFixtureWithEnv(t, func(string) string { return "" })
}

// newConnectionFixtureWithEnv reads OAuth client credentials from getenv, as a
// deployment does.
func newConnectionFixtureWithEnv(t *testing.T, getenv func(string) string) *connectionFixture {
	t.Helper()
	repo, raw, cleanup := db.SetupTestDBWithRawDB(t)
	t.Cleanup(cleanup)
	k := make([]byte, 32)
	_, err := rand.Read(k)
	require.NoError(t, err)
	ring, err := crypto.ParseKeyring("v1:" + base64.StdEncoding.EncodeToString(k))
	require.NoError(t, err)
	v := vault.New(vault.Deps{DB: repo.ORM(), Keys: vault.NewEnvKeyWrapper(ring)})

	providers, err := connections.ProvidersFromCatalog(catalog.MustBuiltin().Manifests(), connections.OAuthClientsFromEnv(getenv))
	require.NoError(t, err)
	store := db.TestConnections(t, repo)
	tokens := connections.NewTokenSource(store, v, providers, nil)
	broker := connections.NewBroker(store, v, providers, nil, "https://api.reliant.example").
		WithAppOrigins([]string{"https://app.reliant.example", "*", "app://bundle"})
	conns := connections.NewService(store, v, providers, tokens, broker, nil).WithOrgConnections(true)
	svc := NewTestConnection(t, WithConnectionDeps(Deps{Connections: conns, Chats: ormstore.NewChatExtStore(repo.ORM())}))
	return &connectionFixture{svc: svc, raw: raw, repo: repo, conns: conns}
}

// StartOAuth relays the provider's redirect back to the web app the request
// came from — its Origin header, which page script cannot set — and only when
// that origin is one the deployment serves. A desktop app names its loopback
// receiver instead. Nothing else can become a relay target.
func TestConnectionService_StartOAuthRelaysToTheRequestOrigin(t *testing.T) {
	f := newConnectionFixtureWithEnv(t, func(k string) string {
		return map[string]string{"RELIANT_OAUTH_SLACK_CLIENT_ID": "id", "RELIANT_OAUTH_SLACK_CLIENT_SECRET": "sec"}[k]
	})
	start := func(ctx context.Context, origin, loopback string) (*connect.Response[reliantv1.StartOAuthResponse], error) {
		req := connect.NewRequest(&reliantv1.StartOAuthRequest{IntegrationId: "slack", RedirectAfter: "/workflow/x", LoopbackRedirect: loopback})
		if origin != "" {
			req.Header().Set("Origin", origin)
		}
		return f.svc.StartOAuth(ctx, req)
	}
	lastReturnTo := func() string {
		var v string
		require.NoError(t, f.raw.QueryRow(`SELECT return_to FROM oauth_flows ORDER BY expires_at DESC LIMIT 1`).Scan(&v))
		return v
	}

	_, err := start(context.Background(), "https://app.reliant.example", "")
	requireConnectCode(t, err, connect.CodeUnauthenticated)

	alice := asConnUser("alice")
	resp, err := start(alice, "https://app.reliant.example", "")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(resp.Msg.AuthorizeUrl, "https://slack.com/oauth/v2/authorize?"), resp.Msg.AuthorizeUrl)
	require.Contains(t, resp.Msg.AuthorizeUrl, "redirect_uri=https%3A%2F%2Fapi.reliant.example%2Fintegrations%2Foauth%2Fslack%2Fcallback")
	require.Equal(t, "https://app.reliant.example/connections/oauth/callback", lastReturnTo())

	_, err = start(alice, "", "http://127.0.0.1:49152/callback")
	require.NoError(t, err)
	require.Equal(t, "http://127.0.0.1:49152/callback", lastReturnTo())

	_, err = start(alice, "https://evil.example", "")
	requireConnectCode(t, err, connect.CodeFailedPrecondition)
	_, err = start(alice, "", "")
	requireConnectCode(t, err, connect.CodeInvalidArgument)
	_, err = start(alice, "https://app.reliant.example", "https://evil.example/callback")
	requireConnectCode(t, err, connect.CodeInvalidArgument)
}

func asConnUser(userID string) context.Context {
	return context.WithValue(context.Background(), auth.UserIDContextKey, userID)
}

func (f *connectionFixture) createKey(t *testing.T, user, integration, name string) *reliantv1.Connection {
	t.Helper()
	resp, err := f.svc.CreateApiKeyConnection(asConnUser(user), connect.NewRequest(&reliantv1.CreateApiKeyConnectionRequest{
		IntegrationId: integration, Name: name, Kind: reliantv1.ApiKeyConnectionKind_API_KEY_CONNECTION_KIND_API_KEY,
		Fields: map[string]string{"api_key": "sk-secret-value-123"},
		// The generic HTTP integration saves a key only with the hosts it
		// may be sent to.
		AllowedHosts: map[bool][]string{true: {"api.example.com"}}[integration == "http"],
	}))
	require.NoError(t, err)
	return resp.Msg.Connection
}

func requireConnectCode(t *testing.T, err error, want connect.Code) {
	t.Helper()
	require.Error(t, err)
	require.Equal(t, want, svcerr.Code(err), "%v", err)
}

func TestConnectionService_RequiresAuthentication(t *testing.T) {
	f := newConnectionFixture(t)
	_, err := f.svc.ListConnections(context.Background(), connect.NewRequest(&reliantv1.ListConnectionsRequest{}))
	requireConnectCode(t, err, connect.CodeUnauthenticated)
	_, err = f.svc.CreateApiKeyConnection(context.Background(), connect.NewRequest(&reliantv1.CreateApiKeyConnectionRequest{}))
	requireConnectCode(t, err, connect.CodeUnauthenticated)
}

func TestConnectionService_CreateListGetNeverReturnSecret(t *testing.T) {
	f := newConnectionFixture(t)
	c := f.createKey(t, "alice", "github", "work")
	require.Equal(t, reliantv1.ConnectionAuthKind_CONNECTION_AUTH_KIND_API_KEY, c.AuthKind)
	require.Equal(t, reliantv1.ConnectionStatus_CONNECTION_STATUS_ACTIVE, c.Status)
	require.True(t, c.IsDefault)

	list, err := f.svc.ListConnections(asConnUser("alice"), connect.NewRequest(&reliantv1.ListConnectionsRequest{}))
	require.NoError(t, err)
	require.Len(t, list.Msg.Connections, 1)
	get, err := f.svc.GetConnection(asConnUser("alice"), connect.NewRequest(&reliantv1.GetConnectionRequest{Id: c.Id}))
	require.NoError(t, err)
	for _, m := range []fmtStringer{c, list.Msg, get.Msg} {
		require.NotContains(t, m.String(), "sk-secret-value-123")
	}
}

type fmtStringer interface{ String() string }

// An org's connections are listed only when the request names the org, and
// only to a live member of it; every row says whose it is. An old client,
// which never names an org, sees exactly its own, as before.
func TestConnectionService_ListConnectionsAddsTheNamedOrgsConnections(t *testing.T) {
	f := newConnectionFixture(t)
	mine := f.createKey(t, "dana", "http", "mine")
	if _, err := f.raw.Exec(`INSERT INTO connections (id, owner_kind, user_id, org_id, integration_id, auth_kind, name, status)
		VALUES ('conn-org', 'org', 'admin', 'org-1', 'http', 'api_key', 'Org key', 'active')`); err != nil {
		t.Fatal(err)
	}
	members := orgMembership{"org-1": {"admin": true, "dana": true}}
	as := func(user string) context.Context { return authz.WithMembership(asConnUser(user), members) }
	list := func(ctx context.Context, org *string) (*connect.Response[reliantv1.ListConnectionsResponse], error) {
		return f.svc.ListConnections(ctx, connect.NewRequest(&reliantv1.ListConnectionsRequest{OrgId: org}))
	}

	own, err := list(as("dana"), nil)
	require.NoError(t, err)
	require.Len(t, own.Msg.Connections, 1)
	require.Equal(t, mine.Id, own.Msg.Connections[0].Id)
	require.Equal(t, reliantv1.ConnectionOwnerKind_CONNECTION_OWNER_KIND_USER, own.Msg.Connections[0].OwnerKind)
	require.Empty(t, own.Msg.Connections[0].OrgId)

	org := "org-1"
	both, err := list(as("dana"), &org)
	require.NoError(t, err)
	require.Len(t, both.Msg.Connections, 2)
	got := both.Msg.Connections[1]
	require.Equal(t, "conn-org", got.Id)
	require.Equal(t, reliantv1.ConnectionOwnerKind_CONNECTION_OWNER_KIND_ORG, got.OwnerKind)
	require.Equal(t, "org-1", got.OrgId)

	_, err = list(as("mallory"), &org)
	requireConnectCode(t, err, connect.CodePermissionDenied)
	// The admin who created it reaches it as the org's, never as their own.
	_, err = f.svc.GetConnection(as("admin"), connect.NewRequest(&reliantv1.GetConnectionRequest{Id: "conn-org"}))
	requireConnectCode(t, err, connect.CodeNotFound)
}

type orgMembership map[string]map[string]bool

func (m orgMembership) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	return m[orgID][userID], true, nil
}

func TestConnectionService_OtherUserGetsNotFoundEverywhere(t *testing.T) {
	f := newConnectionFixture(t)
	c := f.createKey(t, "alice", "http", "work")
	bob := asConnUser("bob")

	_, err := f.svc.GetConnection(bob, connect.NewRequest(&reliantv1.GetConnectionRequest{Id: c.Id}))
	requireConnectCode(t, err, connect.CodeNotFound)
	_, err = f.svc.RenameConnection(bob, connect.NewRequest(&reliantv1.RenameConnectionRequest{Id: c.Id, Name: "x"}))
	requireConnectCode(t, err, connect.CodeNotFound)
	_, err = f.svc.SetDefaultConnection(bob, connect.NewRequest(&reliantv1.SetDefaultConnectionRequest{Id: c.Id}))
	requireConnectCode(t, err, connect.CodeNotFound)
	_, err = f.svc.TestConnection(bob, connect.NewRequest(&reliantv1.TestConnectionRequest{Id: c.Id}))
	requireConnectCode(t, err, connect.CodeNotFound)
	_, err = f.svc.DeleteConnection(bob, connect.NewRequest(&reliantv1.DeleteConnectionRequest{Id: c.Id}))
	requireConnectCode(t, err, connect.CodeNotFound)
	_, err = f.svc.ListConnectionEvents(bob, connect.NewRequest(&reliantv1.ListConnectionEventsRequest{Id: c.Id}))
	requireConnectCode(t, err, connect.CodeNotFound)

	// A truly missing id answers identically.
	_, err = f.svc.GetConnection(bob, connect.NewRequest(&reliantv1.GetConnectionRequest{Id: "conn_missing"}))
	requireConnectCode(t, err, connect.CodeNotFound)

	list, err := f.svc.ListConnections(bob, connect.NewRequest(&reliantv1.ListConnectionsRequest{}))
	require.NoError(t, err)
	require.Empty(t, list.Msg.Connections)

	// Still there for alice.
	_, err = f.svc.GetConnection(asConnUser("alice"), connect.NewRequest(&reliantv1.GetConnectionRequest{Id: c.Id}))
	require.NoError(t, err)
}

func TestConnectionService_ErrorCodes(t *testing.T) {
	f := newConnectionFixture(t)
	alice := asConnUser("alice")
	f.createKey(t, "alice", "http", "work")

	_, err := f.svc.CreateApiKeyConnection(alice, connect.NewRequest(&reliantv1.CreateApiKeyConnectionRequest{
		IntegrationId: "http", Name: "work", Kind: reliantv1.ApiKeyConnectionKind_API_KEY_CONNECTION_KIND_API_KEY,
		Fields: map[string]string{"api_key": "k"}, AllowedHosts: []string{"api.example.com"},
	}))
	requireConnectCode(t, err, connect.CodeAlreadyExists)

	_, err = f.svc.CreateApiKeyConnection(alice, connect.NewRequest(&reliantv1.CreateApiKeyConnectionRequest{
		IntegrationId: "http", Name: "other", Kind: reliantv1.ApiKeyConnectionKind_API_KEY_CONNECTION_KIND_API_KEY,
		Fields: map[string]string{}, AllowedHosts: []string{"api.example.com"},
	}))
	requireConnectCode(t, err, connect.CodeInvalidArgument)

	// github declares where its token goes; a per-connection header is refused.
	_, err = f.svc.CreateApiKeyConnection(alice, connect.NewRequest(&reliantv1.CreateApiKeyConnectionRequest{
		IntegrationId: "github", Name: "n", Kind: reliantv1.ApiKeyConnectionKind_API_KEY_CONNECTION_KIND_API_KEY,
		Fields: map[string]string{"api_key": "k", "header": "x-api-key"},
	}))
	requireConnectCode(t, err, connect.CodeInvalidArgument)

	// github declares no basic method.
	_, err = f.svc.CreateApiKeyConnection(alice, connect.NewRequest(&reliantv1.CreateApiKeyConnectionRequest{
		IntegrationId: "github", Name: "b", Kind: reliantv1.ApiKeyConnectionKind_API_KEY_CONNECTION_KIND_BASIC,
		Fields: map[string]string{"username": "u", "password": "p"},
	}))
	requireConnectCode(t, err, connect.CodeInvalidArgument)

	// A connection is only for a catalog integration.
	_, err = f.svc.CreateApiKeyConnection(alice, connect.NewRequest(&reliantv1.CreateApiKeyConnectionRequest{
		IntegrationId: "linear", Name: "l", Kind: reliantv1.ApiKeyConnectionKind_API_KEY_CONNECTION_KIND_API_KEY,
		Fields: map[string]string{"api_key": "k"},
	}))
	requireConnectCode(t, err, connect.CodeInvalidArgument)

	_, err = f.svc.StartOAuth(alice, connect.NewRequest(&reliantv1.StartOAuthRequest{IntegrationId: "nope"}))
	requireConnectCode(t, err, connect.CodeNotFound)
	// The fixture has no GitHub credentials configured: unavailable, not a crash.
	_, err = f.svc.StartOAuth(alice, connect.NewRequest(&reliantv1.StartOAuthRequest{IntegrationId: "github"}))
	requireConnectCode(t, err, connect.CodeFailedPrecondition)
	_, err = f.svc.CompleteOAuth(alice, connect.NewRequest(&reliantv1.CompleteOAuthRequest{State: "never", Code: "c"}))
	requireConnectCode(t, err, connect.CodeFailedPrecondition)
}

// Every catalog integration that declares auth is listed with each method's
// availability; an unconfigured method says why, for an operator.
func TestConnectionService_ListIntegrationsShowsUnavailableWithReason(t *testing.T) {
	f := newConnectionFixture(t)
	resp, err := f.svc.ListIntegrations(asConnUser("alice"), connect.NewRequest(&reliantv1.ListIntegrationsRequest{}))
	require.NoError(t, err)
	byID := map[string]*reliantv1.Integration{}
	for _, in := range resp.Msg.Integrations {
		byID[in.Id] = in
	}
	gh := byID["github"]
	require.NotNil(t, gh)
	require.Equal(t, "GitHub", gh.DisplayName)
	kinds := []reliantv1.ConnectionAuthKind{}
	for _, m := range gh.Methods {
		kinds = append(kinds, m.Kind)
	}
	require.Equal(t, []reliantv1.ConnectionAuthKind{
		reliantv1.ConnectionAuthKind_CONNECTION_AUTH_KIND_DELEGATED,
		reliantv1.ConnectionAuthKind_CONNECTION_AUTH_KIND_OAUTH2,
		reliantv1.ConnectionAuthKind_CONNECTION_AUTH_KIND_API_KEY,
	}, kinds, "methods in manifest order")
	require.False(t, gh.Methods[1].Available)
	require.Contains(t, gh.Methods[1].UnavailableReason, "RELIANT_OAUTH_GITHUB_CLIENT_ID")
	require.True(t, gh.Methods[2].Available)
	require.Equal(t, "Personal access token", gh.Methods[2].FieldLabels["api_key"])
	require.NotNil(t, byID["http"], "the generic HTTP integration takes saved credentials too")
	require.True(t, byID["http"].RequiresAllowedHosts, "and says its key needs hosts")
	require.False(t, gh.RequiresAllowedHosts)
}

// The generic HTTP integration saves a key with the hosts it may be sent to;
// the connection read back carries them and the grants access mode. Any other
// integration refuses hosts. The request without hosts, which clients older
// than allowed_hosts send, still creates the legacy owner-mode connection.
func TestConnectionService_CreateApiKeyRequiresAllowedHostsForHTTP(t *testing.T) {
	f := newConnectionFixture(t)
	alice := asConnUser("alice")
	req := func(integration string, hosts ...string) *connect.Request[reliantv1.CreateApiKeyConnectionRequest] {
		return connect.NewRequest(&reliantv1.CreateApiKeyConnectionRequest{
			IntegrationId: integration, Name: "n-" + integration, Kind: reliantv1.ApiKeyConnectionKind_API_KEY_CONNECTION_KIND_API_KEY,
			Fields: map[string]string{"api_key": "sk-secret-value-123"}, AllowedHosts: hosts,
		})
	}

	old := req("http")
	old.Msg.Name = "legacy-http"
	legacy, err := f.svc.CreateApiKeyConnection(alice, old)
	require.NoError(t, err, "the old request shape keeps working (semver v1)")
	require.Empty(t, legacy.Msg.Connection.AllowedHosts)
	require.Equal(t, reliantv1.ConnectionAccessMode_CONNECTION_ACCESS_MODE_OWNER, legacy.Msg.Connection.AccessMode)
	_, err = f.svc.CreateApiKeyConnection(alice, req("http", "https://api.example.com/v1"))
	requireConnectCode(t, err, connect.CodeInvalidArgument)
	_, err = f.svc.CreateApiKeyConnection(alice, req("github", "api.example.com"))
	requireConnectCode(t, err, connect.CodeInvalidArgument)

	resp, err := f.svc.CreateApiKeyConnection(alice, req("http", "API.example.com.", "b.example.com"))
	require.NoError(t, err)
	require.Equal(t, []string{"api.example.com", "b.example.com"}, resp.Msg.Connection.AllowedHosts)
	require.Equal(t, reliantv1.ConnectionAccessMode_CONNECTION_ACCESS_MODE_GRANTS, resp.Msg.Connection.AccessMode)

	got, err := f.svc.GetConnection(alice, connect.NewRequest(&reliantv1.GetConnectionRequest{Id: resp.Msg.Connection.Id}))
	require.NoError(t, err)
	require.Equal(t, []string{"api.example.com", "b.example.com"}, got.Msg.Connection.AllowedHosts)
	require.Equal(t, reliantv1.ConnectionAccessMode_CONNECTION_ACCESS_MODE_GRANTS, got.Msg.Connection.AccessMode)

	plain, err := f.svc.CreateApiKeyConnection(alice, req("github"))
	require.NoError(t, err)
	require.Empty(t, plain.Msg.Connection.AllowedHosts)
	require.Equal(t, reliantv1.ConnectionAccessMode_CONNECTION_ACCESS_MODE_OWNER, plain.Msg.Connection.AccessMode)
}

// A connection with allowed hosts is used only where a step names it: it is
// not the first default, and it cannot be chosen as one.
func TestConnectionService_PinnedConnectionIsNeverTheDefault(t *testing.T) {
	f := newConnectionFixture(t)
	alice := asConnUser("alice")
	pinned := f.createKey(t, "alice", "http", "pinned")
	require.False(t, pinned.IsDefault)

	_, err := f.svc.SetDefaultConnection(alice, connect.NewRequest(&reliantv1.SetDefaultConnectionRequest{Id: pinned.Id}))
	requireConnectCode(t, err, connect.CodeFailedPrecondition)
	require.Contains(t, svcerr.ToConnect(err).Message(), "a connection with allowed hosts is used only where a step names it")
}

func TestConnectionService_DefaultRenameDeleteEvents(t *testing.T) {
	f := newConnectionFixture(t)
	alice := asConnUser("alice")
	a := f.createKey(t, "alice", "github", "a")
	b := f.createKey(t, "alice", "github", "b")
	require.True(t, a.IsDefault)
	require.False(t, b.IsDefault)

	set, err := f.svc.SetDefaultConnection(alice, connect.NewRequest(&reliantv1.SetDefaultConnectionRequest{Id: b.Id}))
	require.NoError(t, err)
	require.True(t, set.Msg.Connection.IsDefault)
	got, _ := f.svc.GetConnection(alice, connect.NewRequest(&reliantv1.GetConnectionRequest{Id: a.Id}))
	require.False(t, got.Msg.Connection.IsDefault)

	ren, err := f.svc.RenameConnection(alice, connect.NewRequest(&reliantv1.RenameConnectionRequest{Id: b.Id, Name: "renamed"}))
	require.NoError(t, err)
	require.Equal(t, "renamed", ren.Msg.Connection.Name)

	evs, err := f.svc.ListConnectionEvents(alice, connect.NewRequest(&reliantv1.ListConnectionEventsRequest{Id: b.Id}))
	require.NoError(t, err)
	var kinds []string
	for _, e := range evs.Msg.Events {
		kinds = append(kinds, e.Kind)
	}
	require.Equal(t, []string{"renamed", "default_changed", "created"}, kinds, "newest first")
	require.Equal(t, "user:alice", evs.Msg.Events[0].Actor)

	_, err = f.svc.DeleteConnection(alice, connect.NewRequest(&reliantv1.DeleteConnectionRequest{Id: b.Id}))
	require.NoError(t, err)
	_, err = f.svc.GetConnection(alice, connect.NewRequest(&reliantv1.GetConnectionRequest{Id: b.Id}))
	requireConnectCode(t, err, connect.CodeNotFound)
}

// orgRoleMembership names roles: org -> user -> role.
type orgRoleMembership map[string]map[string]string

func (m orgRoleMembership) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	_, ok := m[orgID][userID]
	return ok, true, nil
}

func (m orgRoleMembership) RoleFresh(_ context.Context, userID, orgID string) (string, bool, error) {
	return m[orgID][userID], true, nil
}

// Administering an org's connection is a person's act: an admin signed in to
// the app may, the same admin through a credential an agent can hold (the CLI
// login, an access token) is refused with reason human_only, and a member is
// refused whatever they hold.
func TestConnectionService_OrgConnectionAdministrationIsHumanOnly(t *testing.T) {
	f := newConnectionFixture(t)
	roles := orgRoleMembership{"org-1": {"ada": "admin", "dana": "member"}}
	as := func(user string, c auth.Credential) context.Context {
		return auth.WithCredential(authz.WithMembership(asConnUser(user), roles), c)
	}
	org := "org-1"
	create := func(ctx context.Context, name string) (*connect.Response[reliantv1.CreateApiKeyConnectionResponse], error) {
		return f.svc.CreateApiKeyConnection(ctx, connect.NewRequest(&reliantv1.CreateApiKeyConnectionRequest{
			IntegrationId: "http", Name: name, Kind: reliantv1.ApiKeyConnectionKind_API_KEY_CONNECTION_KIND_API_KEY,
			Fields: map[string]string{"api_key": "sk-org-secret-1"}, OwnerOrgId: &org, AllowedHosts: []string{"api.example.com"},
		}))
	}
	for _, c := range []auth.Credential{auth.CredentialAccessToken, auth.CredentialOAuthClient, auth.CredentialUnknown} {
		_, err := create(as("ada", c), "by-token")
		requireConnectCode(t, err, connect.CodePermissionDenied)
		var ce *connect.Error
		require.ErrorAs(t, err, &ce)
		require.Equal(t, connections.ReasonHumanOnly, ce.Meta().Get(svcerr.ReasonHeader), "%v", c)
	}
	_, err := create(as("dana", auth.CredentialSession), "by-member")
	requireConnectCode(t, err, connect.CodePermissionDenied)

	made, err := create(as("ada", auth.CredentialSession), "by-person")
	require.NoError(t, err)
	got := made.Msg.Connection
	require.Equal(t, reliantv1.ConnectionOwnerKind_CONNECTION_OWNER_KIND_ORG, got.OwnerKind)
	require.Equal(t, "org-1", got.OrgId)
	require.NotContains(t, made.Msg.String(), "sk-org-secret-1")

	// A member reads it, with any credential; only a person who is an admin
	// renames or deletes it.
	read, err := f.svc.GetConnection(as("dana", auth.CredentialAccessToken), connect.NewRequest(&reliantv1.GetConnectionRequest{Id: got.Id, OwnerOrgId: &org}))
	require.NoError(t, err)
	require.Equal(t, got.Id, read.Msg.Connection.Id)
	_, err = f.svc.DeleteConnection(as("ada", auth.CredentialAccessToken), connect.NewRequest(&reliantv1.DeleteConnectionRequest{Id: got.Id, OwnerOrgId: &org}))
	requireConnectCode(t, err, connect.CodePermissionDenied)
	_, err = f.svc.DeleteConnection(as("dana", auth.CredentialSession), connect.NewRequest(&reliantv1.DeleteConnectionRequest{Id: got.Id, OwnerOrgId: &org}))
	requireConnectCode(t, err, connect.CodePermissionDenied)
	// Without owner_org_id the id names the caller's own: the org's is not found.
	_, err = f.svc.DeleteConnection(as("ada", auth.CredentialSession), connect.NewRequest(&reliantv1.DeleteConnectionRequest{Id: got.Id}))
	requireConnectCode(t, err, connect.CodeNotFound)
	_, err = f.svc.DeleteConnection(as("ada", auth.CredentialSession), connect.NewRequest(&reliantv1.DeleteConnectionRequest{Id: got.Id, OwnerOrgId: &org}))
	require.NoError(t, err)
}
