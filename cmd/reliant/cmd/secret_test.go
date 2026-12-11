// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	secretstorev1 "github.com/reliant-labs/reliant/gen/controlplane/services/secret_store/v1"
	"github.com/reliant-labs/reliant/internal/secretlisting"
)

// fakeSecretStore answers ListUsableSecrets from pages, keyed by the page
// token that asks for each.
type fakeSecretStore struct {
	pages    map[string]*secretstorev1.ListUsableSecretsResponse
	err      error
	requests []*secretstorev1.ListUsableSecretsRequest
}

func (f *fakeSecretStore) ListUsableSecrets(_ context.Context, req *connect.Request[secretstorev1.ListUsableSecretsRequest]) (*connect.Response[secretstorev1.ListUsableSecretsResponse], error) {
	f.requests = append(f.requests, req.Msg)
	if f.err != nil {
		return nil, f.err
	}
	page, ok := f.pages[req.Msg.GetPageToken()]
	if !ok {
		page = &secretstorev1.ListUsableSecretsResponse{}
	}
	return connect.NewResponse(page), nil
}

func secretStorePages() *fakeSecretStore {
	return &fakeSecretStore{pages: map[string]*secretstorev1.ListUsableSecretsResponse{
		"": {
			Secrets: []*secretstorev1.UsableSecret{{
				OrgId: "org-1", OrgName: "Acme", Project: "shop", Environment: "prod", EnvironmentId: "env-1",
				Protected: true, Name: "CLOUDFLARE_API_TOKEN", StoreKind: secretstorev1.SecretStoreKind_SECRET_STORE_KIND_HOSTED,
				IsSet: true, CurrentVersion: 3, UpdatedAt: timestamppb.New(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)),
			}},
			NextPageToken: "p2",
		},
		"p2": {
			Secrets: []*secretstorev1.UsableSecret{{
				OrgId: "org-1", OrgName: "Acme", EnvironmentId: "8c1f", Name: "OLD_KEY",
				StoreKind: secretstorev1.SecretStoreKind_SECRET_STORE_KIND_HOSTED, Orphaned: true,
			}, {
				OrgId: "org-2", OrgName: "Platform", Project: "control-plane", Environment: "prod", EnvironmentId: "prod",
				Name: "STRIPE_KEY", StoreKind: secretstorev1.SecretStoreKind_SECRET_STORE_KIND_SELF_RUN,
			}},
			Errors: []*secretstorev1.UsableSecretEnvironmentError{{Project: "shop", Environment: "staging", Message: "store unavailable"}},
		},
	}}
}

// runSecretCmd runs `reliant secret <args>` against store.
func runSecretCmd(t *testing.T, store *fakeSecretStore, args ...string) (string, string, error) {
	t.Helper()
	prev := secretListClient
	secretListClient = func(context.Context, *cobra.Command) (secretlisting.Client, error) { return store, nil }
	t.Cleanup(func() { secretListClient = prev })
	var out, errOut bytes.Buffer
	cmd := newSecretCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	return out.String(), errOut.String(), err
}

func TestSecretListPagesAndPrintsRefs(t *testing.T) {
	store := secretStorePages()
	out, errOut, err := runSecretCmd(t, store, "list", "--metadata")
	require.NoError(t, err, "a failed environment does not fail the listing")
	require.Len(t, store.requests, 2, "every page is read")
	require.Equal(t, "p2", store.requests[1].GetPageToken())
	require.True(t, store.requests[0].GetIncludeMetadata())
	require.Nil(t, store.requests[0].OrgId, "an unset flag is absent, not empty: every org")
	require.Nil(t, store.requests[0].Project)

	require.Contains(t, out, "SECRET")
	require.Regexp(t, `shop/prod/CLOUDFLARE_API_TOKEN\s+Acme\s+hosted\s+yes\s+3\s+2026-11-30T12:00:00Z`, out)
	require.Regexp(t, `Acme/\(orphaned env 8c1f\)/OLD_KEY\s+Acme\s+hosted\s+no\s+-\s+-\s+orphaned: its environment was deleted`, out)
	require.Regexp(t, `control-plane/prod/STRIPE_KEY\s+Platform\s+self-run`, out)
	require.Equal(t, "warning: could not list shop/staging: store unavailable\n", errOut, "per-environment errors go to stderr")
}

func TestSecretListFlagsBecomeTheFilter(t *testing.T) {
	store := &fakeSecretStore{}
	out, _, err := runSecretCmd(t, store, "list", "--name", "cloudflare", "--project", "shop", "--env", "prod", "--org", "org-1")
	require.NoError(t, err)
	require.Equal(t, "No usable secrets found (or you are not signed in as a member of an org that has any).\n", out)
	req := store.requests[0]
	require.Equal(t, "cloudflare", req.GetNameContains(), "--name is name_contains")
	require.Equal(t, "shop", req.GetProject())
	require.Equal(t, "prod", req.GetEnvironment())
	require.Equal(t, "org-1", req.GetOrgId())
	require.False(t, req.GetIncludeMetadata())
}

func TestSecretListJSONIsStable(t *testing.T) {
	out, _, err := runSecretCmd(t, secretStorePages(), "list", "--json")
	require.NoError(t, err)
	var doc struct {
		Secrets []map[string]any `json:"secrets"`
		Errors  []map[string]any `json:"errors"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &doc))
	require.Len(t, doc.Secrets, 3)
	first := doc.Secrets[0]
	require.Equal(t, "Acme/(orphaned env 8c1f)/OLD_KEY", first["ref"], "sorted by ref")
	require.Equal(t, true, first["orphaned"])
	byRef := map[string]map[string]any{}
	for _, s := range doc.Secrets {
		byRef[s["ref"].(string)] = s
	}
	cf := byRef["shop/prod/CLOUDFLARE_API_TOKEN"]
	require.Equal(t, "CLOUDFLARE_API_TOKEN", cf["name"])
	require.Equal(t, "shop", cf["project"])
	require.Equal(t, "prod", cf["environment"])
	require.Equal(t, "env-1", cf["environment_id"])
	require.Equal(t, "Acme", cf["org_name"])
	require.Equal(t, "hosted", cf["store"])
	require.Equal(t, "unknown", cf["exec"])
	require.Equal(t, true, cf["protected"])
	require.Equal(t, map[string]any{"is_set": true, "current_version": float64(3), "updated_at": "2026-11-30T12:00:00Z"}, cf["metadata"])
	require.Equal(t, "self-run", byRef["control-plane/prod/STRIPE_KEY"]["store"])
	require.Equal(t, []map[string]any{{"project": "shop", "environment": "staging", "message": "store unavailable"}}, doc.Errors)
}

func TestSecretListFailsOnlyWhenNothingCouldBeListed(t *testing.T) {
	store := &fakeSecretStore{pages: map[string]*secretstorev1.ListUsableSecretsResponse{"": {
		Errors: []*secretstorev1.UsableSecretEnvironmentError{{EnvironmentId: "env-9", Message: "store unavailable"}},
	}}}
	_, errOut, err := runSecretCmd(t, store, "list")
	require.EqualError(t, err, "no environment could be listed")
	require.Contains(t, errOut, "could not list environment env-9: store unavailable")

	_, _, err = runSecretCmd(t, &fakeSecretStore{err: connect.NewError(connect.CodeUnimplemented, nil)}, "list")
	require.ErrorContains(t, err, "predates ListUsableSecrets")
}
