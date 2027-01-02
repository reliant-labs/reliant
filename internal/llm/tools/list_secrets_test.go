package tools

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rctx"
)

type fakeSecretLister struct {
	listing SecretListing
	err     error
	// filters are the filters each call asked with; users who asked.
	filters []SecretFilter
	users   []string
}

func (f *fakeSecretLister) ListUsableSecrets(_ context.Context, userID string, sf SecretFilter) (SecretListing, error) {
	f.filters = append(f.filters, sf)
	f.users = append(f.users, userID)
	return f.listing, f.err
}

type fakeSecretProjects map[string]*db.Project

func (f fakeSecretProjects) GetProject(_ context.Context, id string) (*db.Project, error) {
	if p, ok := f[id]; ok {
		return p, nil
	}
	return nil, errors.New("no such project")
}

func (f fakeSecretProjects) ListRepoForgeAppsByProject(context.Context, string) ([]core.RepoForgeApp, error) {
	return nil, nil
}

func (f fakeSecretProjects) ListProjectHostedAppLinks(context.Context, []string) ([]core.ProjectHostedAppLink, error) {
	return nil, nil
}

func (f fakeSecretProjects) OrgAppProject(context.Context, string, string) (string, error) {
	return "", nil
}

// linkedSecretProjects is a chat's project with apps linked to it.
type linkedSecretProjects struct {
	fakeSecretProjects
	apps []string
	err  error
}

func (f linkedSecretProjects) ListProjectHostedAppLinks(context.Context, []string) ([]core.ProjectHostedAppLink, error) {
	var links []core.ProjectHostedAppLink
	for _, app := range f.apps {
		links = append(links, core.ProjectHostedAppLink{AppName: app})
	}
	return links, f.err
}

// linkedTo is the chat's project in org-1, with no forge name and these apps
// linked to it.
func linkedTo(apps ...string) linkedSecretProjects {
	org := "org-1"
	return linkedSecretProjects{fakeSecretProjects: fakeSecretProjects{"proj-1": {ID: "proj-1", OrgID: &org}}, apps: apps}
}

func secretToolChat() triggerCallerStore {
	return triggerCallerStore{chat: &db.Chat{ID: "chat", UserID: "owner", ProjectID: "proj-1"}}
}

func forgeProject(name string) fakeSecretProjects {
	return fakeSecretProjects{"proj-1": {ID: "proj-1", IsForge: true, ForgeProjectName: &name}}
}

func runListSecrets(t *testing.T, tool Tool, input string) ToolResponse {
	t.Helper()
	ctx := rctx.NewToolContext(context.Background(), "chat", "thread", nil, nil)
	resp, err := tool.Run(ctx, ToolCall{ID: "call", Name: ToolListSecrets, Input: input})
	require.NoError(t, err)
	return resp
}

// The description is what stands between an agent and the incident this
// tool exists for: it must say values are never returned, how to ask to use
// one, and never to go scraping for values elsewhere.
func TestListSecretsDescriptionForbidsLookingForValuesElsewhere(t *testing.T) {
	d := NewListSecretsTool(nil, nil, nil).Description()
	for _, want := range []string{
		"never by value",
		"Secret VALUES are never returned",
		"run_with_secrets",
		"reliant secret exec",
		"tell the user which secret",
		"NEVER look for secret values anywhere else",
		"Kubernetes Secrets",
		"GCP Secret Manager",
		"OpenBao directly",
		".env files",
		"other machines",
		"mint a second credential",
	} {
		require.Contains(t, d, want)
	}
}

func TestListSecretsListsRefsAndMetadataAsTheOwner(t *testing.T) {
	updated := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	lister := &fakeSecretLister{listing: SecretListing{
		Secrets: []UsableSecret{
			{OrgID: "org-1", OrgName: "Acme", Project: "shop", Environment: "prod", EnvironmentID: "env-1", Protected: true, Name: "CLOUDFLARE_API_TOKEN", Store: "hosted", Exec: "unknown",
				Metadata: &UsableSecretMetadata{IsSet: true, CurrentVersion: 3, UpdatedAt: &updated}},
			{OrgID: "org-1", OrgName: "Acme", EnvironmentID: "8c1f", Name: "OLD_KEY", Store: "hosted", Orphaned: true, Exec: "unknown"},
			{OrgID: "org-2", OrgName: "Platform", Project: "control-plane", Environment: "prod", EnvironmentID: "prod", Name: "STRIPE_KEY", Store: "self-run", Exec: "unknown"},
		},
		Errors: []UsableSecretError{{Project: "shop", Environment: "staging", Message: "store unavailable"}},
	}}
	tool := NewListSecretsTool(secretToolChat(), forgeProject("shop"), lister)

	resp := runListSecrets(t, tool, `{"project":"*","name_contains":" key ","include_metadata":true}`)
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, []string{"owner"}, lister.users, "the listing is the run owner's")
	require.Equal(t, SecretFilter{NameContains: "key", IncludeMetadata: true}, lister.filters[0], `project "*" lists every project`)

	require.Contains(t, resp.Content, "- shop/prod/CLOUDFLARE_API_TOKEN (org Acme; store hosted; protected environment; version 3; updated 2026-11-30T12:00:00Z)")
	require.Contains(t, resp.Content, "- Acme/(orphaned env 8c1f)/OLD_KEY (org Acme; store hosted; orphaned: its environment was deleted)")
	require.Contains(t, resp.Content, "- control-plane/prod/STRIPE_KEY (org Platform; store self-run)")
	require.Contains(t, resp.Content, "values are never shown")
	require.Contains(t, resp.Content, "- shop/staging: store unavailable")
}

// The output and its metadata carry names and metadata only: UsableSecret is
// an allow-list, and a field that could hold a value must be a decision made
// here, not an accident.
func TestUsableSecretCarriesNamesAndMetadataOnly(t *testing.T) {
	allowed := []string{"CurrentVersion", "EnvironmentID", "EnvironmentKind", "Environment", "Exec", "IsSet", "Message", "Metadata", "Name", "OrgID", "OrgName", "Orphaned", "Project", "Protected", "Store", "UpdatedAt"}
	var got []string
	for _, typ := range []reflect.Type{reflect.TypeOf(UsableSecret{}), reflect.TypeOf(UsableSecretMetadata{}), reflect.TypeOf(UsableSecretError{})} {
		for i := 0; i < typ.NumField(); i++ {
			got = append(got, typ.Field(i).Name)
		}
	}
	sort.Strings(allowed)
	got = sortedUnique(got)
	require.Equal(t, allowed, got, "a new field on a listed secret must be added to this allow-list deliberately, and must never carry a value")
}

// With no project named, the listing defaults to the forge project the
// chat's checkout names in its forge.yaml, and says how to widen it.
func TestListSecretsDefaultsToTheCheckoutsForgeProject(t *testing.T) {
	lister := &fakeSecretLister{}
	tool := NewListSecretsTool(secretToolChat(), forgeProject("shop"), lister)

	resp := runListSecrets(t, tool, `{}`)
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, "shop", lister.filters[0].Project)
	require.Contains(t, resp.Content, `No usable secrets found in project shop (or the user is not signed in as a member of an org that has any).`)
	require.Contains(t, resp.Content, "do not look for its value anywhere else", "an empty list is not silent success")
	require.Contains(t, resp.Content, `project="*"`)

	// "<project>/<env>" already names the project.
	runListSecrets(t, tool, `{"environment":"billing/prod"}`)
	require.Equal(t, SecretFilter{Environment: "billing/prod"}, lister.filters[1])

	// No forge project known: every project, silently.
	runListSecrets(t, NewListSecretsTool(secretToolChat(), fakeSecretProjects{}, lister), `{}`)
	require.Equal(t, SecretFilter{}, lister.filters[2])
	runListSecrets(t, NewListSecretsTool(secretToolChat(), nil, lister), `{}`)
	require.Equal(t, SecretFilter{}, lister.filters[3])
}

func TestListSecretsReportsFailuresAndAbsence(t *testing.T) {
	resp := runListSecrets(t, NewListSecretsTool(secretToolChat(), nil, &fakeSecretLister{err: errors.New("no live sign-in")}), `{}`)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "Could not list secrets: no live sign-in")

	resp = runListSecrets(t, NewListSecretsTool(secretToolChat(), nil, nil), `{}`)
	require.True(t, resp.IsError)
	require.Equal(t, secretsUnavailable, resp.Content)
}

// list_secrets only reads names, so an unattended run keeps it; it sits at
// the orchestrator tier; and a deployment without a control plane is never
// offered it at all.
func TestListSecretsReachability(t *testing.T) {
	require.Empty(t, UnattendedWithholding(ToolListSecrets), "reading names is allowed unattended")
	require.Equal(t, PermissionOrchestrator, MinimumPermissionForTool(ToolListSecrets))
	require.False(t, NeedsMachine(ToolListSecrets), "it acts through the control plane, not the run's machine")

	unattended := unattendedCaps(PermissionOrchestrator, []string{ToolListSecrets}, nil, true)
	require.True(t, unattended.Offers(ToolListSecrets))

	sub := unattendedCaps(PermissionMutating, []string{ToolListSecrets}, nil, false)
	require.False(t, sub.Offers(ToolListSecrets), "below the orchestrator tier")

	selfHosted := ResolveCapabilities(CapabilityInputs{
		Access:         ResolveToolAccess([]string{ToolListSecrets}, []string{"*"}, nil),
		Permission:     PermissionOrchestrator,
		NoControlPlane: true,
	})
	require.False(t, selfHosted.Offers(ToolListSecrets))
	require.False(t, selfHosted.CanLoad(ToolListSecrets))
	require.False(t, selfHosted.Searchable(ToolListSecrets))
	require.Contains(t, selfHosted.Explain(ToolListSecrets), "does not exist")

	// The fact survives the wire, so execute_tools on any worker agrees.
	require.True(t, CapabilitiesFromProto(selfHosted.Proto()).NoControlPlane)

	require.False(t, NewToolsFactory(nil).HasControlPlane())
	require.True(t, NewToolsFactory(&ToolsOptions{SecretLister: &fakeSecretLister{}}).HasControlPlane())
}

// A project with no forge name lists its only app's secrets.
func TestListSecretsDefaultsToTheOnlyLinkedApp(t *testing.T) {
	lister := &fakeSecretLister{}
	tool := NewListSecretsTool(secretToolChat(), linkedTo("shop"), lister)

	resp := runListSecrets(t, tool, `{}`)
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, "shop", lister.filters[0].Project)
	require.Contains(t, resp.Content, `"shop" is the only app of this chat's project`)
	require.Contains(t, resp.Content, `project="*"`)
}

// With several apps and no forge name none is picked and not all are listed.
// A call that says which, or every one, or one environment by id, is answered.
func TestListSecretsAsksWhichOfSeveralApps(t *testing.T) {
	lister := &fakeSecretLister{}
	tool := NewListSecretsTool(secretToolChat(), linkedTo("shop-admin", "shop"), lister)

	resp := runListSecrets(t, tool, `{"environment":"prod"}`)
	require.True(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, `This project has shop and shop-admin. Say which: call again with project set to one of them, or project="*" to list every project.`)
	require.Empty(t, lister.filters, "nothing is listed until the caller says which")

	for _, tc := range []struct {
		input string
		want  SecretFilter
	}{
		{`{"project":"shop"}`, SecretFilter{Project: "shop"}},
		{`{"project":"*"}`, SecretFilter{}},
		{`{"environment":"shop/prod"}`, SecretFilter{Environment: "shop/prod"}},
		{`{"environment":"6b0d3c3e-7d55-4a3e-9f0a-2a3f2f1e9c11"}`, SecretFilter{Environment: "6b0d3c3e-7d55-4a3e-9f0a-2a3f2f1e9c11"}},
		// The project's apps are its own org's.
		{`{"org_id":"org-2"}`, SecretFilter{OrgID: "org-2"}},
	} {
		resp = runListSecrets(t, tool, tc.input)
		require.False(t, resp.IsError, resp.Content)
		require.Equal(t, tc.want, lister.filters[len(lister.filters)-1], tc.input)
	}
}

// A forge name stays the default however many apps the project has, and when
// its apps cannot be read. Without one, a failed read lists nothing: what was
// not read may be a second app.
func TestListSecretsKeepsTheForgeNameAndNeverGuesses(t *testing.T) {
	lister := &fakeSecretLister{}
	named := linkedTo("admin", "blog")
	name := "shop"
	named.fakeSecretProjects["proj-1"].ForgeProjectName = &name
	resp := runListSecrets(t, NewListSecretsTool(secretToolChat(), named, lister), `{}`)
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, "shop", lister.filters[0].Project)
	require.Contains(t, resp.Content, "this chat's project (its forge.yaml)")

	named.err = errors.New("down")
	resp = runListSecrets(t, NewListSecretsTool(secretToolChat(), named, lister), `{}`)
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, "shop", lister.filters[1].Project)

	unread := linkedTo("shop")
	unread.err = errors.New("down")
	resp = runListSecrets(t, NewListSecretsTool(secretToolChat(), unread, lister), `{}`)
	require.True(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "Could not list secrets")
	require.Len(t, lister.filters, 2)
}
