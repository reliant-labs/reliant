// Copyright (c) 2025 Reliant Labs
package secretlisting

import (
	"context"
	"sort"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"

	secretstorev1 "github.com/reliant-labs/reliant/gen/controlplane/services/secret_store/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/rctx"
)

type ownerChat struct{ chat *db.Chat }

func (o ownerChat) GetChat(context.Context, string) (*db.Chat, error) { return o.chat, nil }

// ListUsableSecrets authorizes from the caller's PERSON identity: called with
// reliant's internal-service token it answers an empty list. So list_secrets,
// end to end, must reach the control plane as the run's owner: the chat's
// user, with that user's own session, and nothing else.
func TestListSecretsToolCallsAsTheRunOwner(t *testing.T) {
	client := &fakeClient{pages: map[string]*secretstorev1.ListUsableSecretsResponse{
		"": {Secrets: []*secretstorev1.UsableSecret{{Name: "CLOUDFLARE_API_TOKEN", Project: "shop", Environment: "prod"}}},
	}}
	var asked []string
	lister := New(Deps{Client: client, Session: func(_ context.Context, u string) (string, bool) {
		asked = append(asked, u)
		return map[string]string{"owner-1": "owner-1-session"}[u], u == "owner-1"
	}})
	tool := tools.NewListSecretsTool(ownerChat{chat: &db.Chat{ID: "chat", UserID: "owner-1"}}, nil, lister)

	resp, err := tool.Run(rctx.NewToolContext(context.Background(), "chat", "thread", nil, nil),
		tools.ToolCall{ID: "call", Name: tools.ToolListSecrets, Input: `{"project":"*"}`})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "shop/prod/CLOUDFLARE_API_TOKEN")
	require.Equal(t, []string{"owner-1"}, asked, "the session asked for is the run owner's")
	require.Equal(t, []string{"Bearer owner-1-session"}, client.auth, "the request carries the owner's own credential")
}

type fakeClient struct {
	auth  []string
	pages map[string]*secretstorev1.ListUsableSecretsResponse
}

func (f *fakeClient) ListUsableSecrets(_ context.Context, req *connect.Request[secretstorev1.ListUsableSecretsRequest]) (*connect.Response[secretstorev1.ListUsableSecretsResponse], error) {
	f.auth = append(f.auth, req.Header().Get("Authorization"))
	page := f.pages[req.Msg.GetPageToken()]
	if page == nil {
		page = &secretstorev1.ListUsableSecretsResponse{}
	}
	return connect.NewResponse(page), nil
}

// The worker lists as the run's owner, with the session the run carries,
// and never without one.
func TestControllerListsAsTheOwnersSession(t *testing.T) {
	client := &fakeClient{pages: map[string]*secretstorev1.ListUsableSecretsResponse{
		"":  {Secrets: []*secretstorev1.UsableSecret{{Name: "A", Project: "shop", Environment: "prod"}}, NextPageToken: "2"},
		"2": {Secrets: []*secretstorev1.UsableSecret{{Name: "B", Project: "shop", Environment: "prod"}}, NextPageToken: "2"},
	}}
	sessions := map[string]string{"owner": "owner-jwt"}
	c := New(Deps{Client: client, Session: func(_ context.Context, u string) (string, bool) { s, ok := sessions[u]; return s, ok }})

	listing, err := c.ListUsableSecrets(context.Background(), "owner", tools.SecretFilter{})
	require.NoError(t, err)
	require.Len(t, listing.Secrets, 2, "a repeated page token ends the listing")
	require.Equal(t, []string{"Bearer owner-jwt", "Bearer owner-jwt"}, client.auth)

	_, err = c.ListUsableSecrets(context.Background(), "stranger", tools.SecretFilter{})
	require.True(t, svcerr.IsFailedPrecondition(err), "no live sign-in is the user's to fix: %v", err)
	require.Len(t, client.auth, 2, "nothing is sent without the owner's session")
}

// A run held to its own session lists with that one, or not at all.
func TestControllerListsWithTheRunsOwnSession(t *testing.T) {
	client := &fakeClient{pages: map[string]*secretstorev1.ListUsableSecretsResponse{"": {}}}
	c := New(Deps{Client: client})
	auth.SetUserJWT("own-session-owner", "left-by-another-run")
	t.Cleanup(func() { auth.SetUserJWT("own-session-owner", "") })

	_, err := c.ListUsableSecrets(auth.WithRunSession(context.Background(), "own-session-owner", ""), "own-session-owner", tools.SecretFilter{})
	require.True(t, svcerr.IsFailedPrecondition(err), "%v", err)
	require.Empty(t, client.auth)

	_, err = c.ListUsableSecrets(auth.WithRunSession(context.Background(), "own-session-owner", "its-own"), "own-session-owner", tools.SecretFilter{})
	require.NoError(t, err)
	require.Equal(t, []string{"Bearer its-own"}, client.auth)
}

func TestFromProtoSetsMetadataOnlyWhenSent(t *testing.T) {
	bare := FromProto(&secretstorev1.UsableSecret{Name: "A", StoreKind: secretstorev1.SecretStoreKind_SECRET_STORE_KIND_SELF_RUN})
	require.Nil(t, bare.Metadata)
	require.Equal(t, "self-run", bare.Store)
	require.Equal(t, "unknown", bare.Exec, "a Phase 1 server does not evaluate exec")

	withMeta := FromProto(&secretstorev1.UsableSecret{Name: "A", IsSet: true, CurrentVersion: 2, Exec: secretstorev1.ExecUse_EXEC_USE_NEEDS_GRANT})
	require.Equal(t, &tools.UsableSecretMetadata{IsSet: true, CurrentVersion: 2}, withMeta.Metadata)
	require.Equal(t, "needs_grant", withMeta.Exec)
}

// The wire messages this package reads carry names and metadata only. The
// control plane pins the same allow-list on its side; this copy fails here
// the day a vendored contract adds a field FromProto would have to decide
// about.
func TestUsableSecretWireFieldsAreNamesAndMetadataOnly(t *testing.T) {
	fields := func(m protoreflect.ProtoMessage) []string {
		var names []string
		fs := m.ProtoReflect().Descriptor().Fields()
		for i := 0; i < fs.Len(); i++ {
			names = append(names, string(fs.Get(i).Name()))
		}
		sort.Strings(names)
		return names
	}
	require.Equal(t, []string{"current_version", "environment", "environment_id", "environment_kind", "exec", "is_set", "name", "org_id", "org_name", "orphaned", "project", "protected", "store_kind", "updated_at"},
		fields(&secretstorev1.UsableSecret{}))
	require.Equal(t, []string{"environment", "environment_id", "message", "org_id", "project"}, fields(&secretstorev1.UsableSecretEnvironmentError{}))
	require.Equal(t, []string{"errors", "next_page_token", "secrets"}, fields(&secretstorev1.ListUsableSecretsResponse{}))
}
