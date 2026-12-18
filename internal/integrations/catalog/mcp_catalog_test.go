// Copyright (c) 2025 Reliant Labs

package catalog_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
)

const (
	scopeDrive  = "https://www.googleapis.com/auth/drive"
	scopeDocs   = "https://www.googleapis.com/auth/documents"
	scopeSlides = "https://www.googleapis.com/auth/presentations"
	scopeTasks  = "https://www.googleapis.com/auth/tasks"

	// declineGuidance is the sentence every curated description of a write
	// tool ends with (design §4.2).
	declineGuidance = "If the user declines the confirmation, stop and acknowledge; do not retry or use another write tool unless asked."
)

func builtinManifest(t *testing.T, id string) *reliantv1.IntegrationManifest {
	t.Helper()
	m, err := catalog.MustBuiltin().Manifest(id, 1)
	require.NoError(t, err)
	return m
}

// The google manifest holds the shared grant and nothing else: the shared
// client's oauth2 with incremental consent, the identity probe, and no
// revoke, which could take gmail, sheets and calendar down with it.
func TestGoogleManifestIsTheSharedGrant(t *testing.T) {
	m := builtinManifest(t, "google")
	assert.Equal(t, "Google", m.GetDisplayName(), "missing_scopes messages name the owner by its display name")
	assert.Empty(t, m.GetActions())
	assert.Empty(t, m.GetTriggers())
	assert.Nil(t, m.GetConnection().GetUse())

	o, ok := manifest.Method(m.GetConnection(), manifest.AuthOAuth2)
	require.True(t, ok)
	oauth := o.GetOauth2()
	assert.Equal(t, []string{"openid", "email"}, oauth.GetScopes(), "consumers add their own scopes; the base is identity only")
	assert.Equal(t, "S256", oauth.GetPkce())
	assert.Equal(t, map[string]string{"access_type": "offline", "prompt": "consent", "include_granted_scopes": "true"}, oauth.GetAuthorizeParams())
	assert.Nil(t, oauth.GetRevoke(), "revoking the shared client's token may remove the user's whole Google grant")
	assert.Equal(t, "response.sub", m.GetConnection().GetProbe().GetExternalId())

	idVar, secretVar := connections.OAuthClientEnv(m.GetId())
	assert.Equal(t, "RELIANT_OAUTH_GOOGLE_CLIENT_ID", idVar)
	assert.Equal(t, "RELIANT_OAUTH_GOOGLE_CLIENT_SECRET", secretVar)
}

// Drive exposes every one of the live server's 18 tools, as agent-only,
// server-placed go:mcp actions that Google confirms itself (elicitation), on
// the google connection with the full drive scope.
func TestGoogleDriveManifest(t *testing.T) {
	m := builtinManifest(t, "google_drive")
	assert.Equal(t, "google", m.GetConnection().GetUse().GetIntegration())
	assert.Equal(t, []string{scopeDrive}, m.GetConnection().GetUse().GetScopes(), "full drive (one line to switch to drive.file)")
	assert.Empty(t, m.GetConnection().GetAuth())
	b := m.GetMcp()
	assert.Equal(t, "https://drivemcp.googleapis.com/mcp/v1", b.GetUrl())
	assert.Equal(t, manifest.McpElicitationForm, b.GetElicitation())
	assert.Equal(t, []string{manifest.McpIncludeAll}, b.GetInclude())
	assert.Empty(t, b.GetExclude())
	require.Len(t, b.GetSnapshot(), 18)
	require.Len(t, m.GetActions(), 18, "every Drive tool is exposed")

	var writes []string
	for _, a := range m.GetActions() {
		assertDerived(t, m, a)
		assert.Equal(t, manifest.ConfirmNever, a.GetConfirm(), "%s: Google confirms Drive writes itself", a.GetId())
		if a.GetMutates() {
			writes = append(writes, a.GetMcpTool())
		}
	}
	slices.Sort(writes)
	assert.Equal(t, []string{
		"add_comment_reply", "copy_file", "create_file", "request_access", "resolve_comment_thread",
		"share_file", "trash_file", "update_file", "upload_file_revision",
	}, writes, "the writes are exactly the tools without readOnlyHint")
	for _, name := range []string{"search_files", "read_file_content", "download_file_content", "share_file", "add_comment_reply"} {
		_, ok := manifest.McpSnapshotTool(m, name)
		assert.True(t, ok, name)
	}
}

// Docs exposes read_doc and update_doc on the documents scope. update_doc's
// vendor description is far over the cap, so its curated one is used, and
// ends with the guidance for a declined confirmation.
func TestGoogleDocsManifest(t *testing.T) {
	m := builtinManifest(t, "google_docs")
	assert.Equal(t, "google", m.GetConnection().GetUse().GetIntegration())
	assert.Equal(t, []string{scopeDocs}, m.GetConnection().GetUse().GetScopes())
	require.Len(t, m.GetActions(), 2)
	for _, a := range m.GetActions() {
		assertDerived(t, m, a)
	}

	read := action(t, m, "read_doc")
	assert.False(t, read.GetMutates())
	assert.Equal(t, "Read document", read.GetDisplayName(), "no trailing period from the vendor's title")

	update := action(t, m, "update_doc")
	assert.True(t, update.GetMutates())
	assert.Equal(t, "Update document", update.GetDisplayName())
	vendor, ok := manifest.McpSnapshotTool(m, "update_doc")
	require.True(t, ok)
	require.Greater(t, utf8.RuneCountInString(vendor.GetDescription()), manifest.MaxMcpToolDescription, "the curated override exists because of this")
	assert.LessOrEqual(t, utf8.RuneCountInString(update.GetDescription()), manifest.MaxMcpToolDescription)
	assert.NotEqual(t, vendor.GetDescription(), update.GetDescription())
	assert.True(t, strings.HasSuffix(update.GetDescription(), declineGuidance), "update_doc's description must end with the §4.2 guidance")
	for _, req := range []string{"insertText", "replaceAllText", "deleteContentRange", "updateTextStyle", "read_doc", "highest index to the lowest"} {
		assert.Contains(t, update.GetDescription(), req)
	}
	assert.NotEmpty(t, update.GetSummary())
}

// Slides exposes its four tools on the presentations scope. Like update_doc,
// update_presentation's vendor description is far over the cap, so its
// curated one is used, and ends with the guidance for a declined
// confirmation. Google's titles all say "Google Slides: ", which the display
// names drop.
func TestGoogleSlidesManifest(t *testing.T) {
	m := builtinManifest(t, "google_slides")
	assert.Equal(t, "google", m.GetConnection().GetUse().GetIntegration())
	assert.Equal(t, []string{scopeSlides}, m.GetConnection().GetUse().GetScopes())
	assert.Empty(t, m.GetConnection().GetAuth())
	b := m.GetMcp()
	assert.Equal(t, "https://slidesmcp.googleapis.com/mcp/v1", b.GetUrl())
	assert.Equal(t, manifest.McpElicitationForm, b.GetElicitation())
	assert.Equal(t, []string{manifest.McpIncludeAll}, b.GetInclude())
	assert.Empty(t, b.GetExclude())
	require.Len(t, m.GetActions(), 4, "every Slides tool is exposed")
	for _, a := range m.GetActions() {
		assertDerived(t, m, a)
		assert.Equal(t, manifest.ConfirmNever, a.GetConfirm(), "%s: Google confirms Slides writes itself", a.GetId())
		assert.NotContains(t, a.GetDisplayName(), "Google Slides", a.GetId())
	}
	assert.Equal(t, []string{"update_presentation"}, writes(m))
	assert.Equal(t, "Read slide thumbnail", action(t, m, "read_slide_page_thumbnail").GetDisplayName())

	update := action(t, m, "update_presentation")
	assert.Equal(t, "Update presentation", update.GetDisplayName())
	vendor, ok := manifest.McpSnapshotTool(m, "update_presentation")
	require.True(t, ok)
	require.Greater(t, utf8.RuneCountInString(vendor.GetDescription()), manifest.MaxMcpToolDescription, "the curated override exists because of this")
	assert.LessOrEqual(t, utf8.RuneCountInString(update.GetDescription()), manifest.MaxMcpToolDescription)
	assert.True(t, strings.HasSuffix(update.GetDescription(), declineGuidance), "update_presentation's description must end with the §4.2 guidance")
	for _, req := range []string{"createSlide", "insertText", "replaceAllText", "updateTextStyle", "createTable", "createImage", "deleteObject", "read_presentation", "highest index to the lowest"} {
		assert.Contains(t, update.GetDescription(), req)
	}
	assert.NotEmpty(t, update.GetSummary())
}

// Tasks exposes all twelve tools on the tasks scope; the writes are exactly
// the tools Google does not mark read-only.
func TestGoogleTasksManifest(t *testing.T) {
	m := builtinManifest(t, "google_tasks")
	assert.Equal(t, "google", m.GetConnection().GetUse().GetIntegration())
	assert.Equal(t, []string{scopeTasks}, m.GetConnection().GetUse().GetScopes(), "full tasks: most of the tools write")
	b := m.GetMcp()
	assert.Equal(t, "https://tasksmcp.googleapis.com/mcp/v1", b.GetUrl())
	assert.Equal(t, manifest.McpElicitationForm, b.GetElicitation())
	assert.Equal(t, []string{manifest.McpIncludeAll}, b.GetInclude())
	assert.Empty(t, b.GetExclude())
	require.Len(t, m.GetActions(), 12, "every Tasks tool is exposed")
	for _, a := range m.GetActions() {
		assertDerived(t, m, a)
		assert.Equal(t, manifest.ConfirmNever, a.GetConfirm(), "%s: Google confirms Tasks writes itself", a.GetId())
	}
	assert.Equal(t, []string{
		"complete_task", "create_task", "create_task_list", "delete_task", "move_task",
		"uncomplete_task", "undelete_task", "update_task", "update_task_list",
	}, writes(m))
}

// Chat exposes every tool on the least set of chat scopes that covers them:
// never chat.spaces (edit and delete spaces) or chat.messages (edit and
// delete any message). create_conversation's historyOn is the one input that
// would need chat.spaces, so its curated description tells the model to leave
// it unset. Every tool has a short display name; Google's are sentences, and
// three tools have none.
func TestGoogleChatManifest(t *testing.T) {
	m := builtinManifest(t, "google_chat")
	assert.Equal(t, "google", m.GetConnection().GetUse().GetIntegration())
	const chat = "https://www.googleapis.com/auth/chat."
	assert.ElementsMatch(t, []string{
		chat + "spaces.readonly", chat + "spaces.create",
		chat + "messages.readonly", chat + "messages.create", chat + "messages.reactions.create",
		chat + "memberships", chat + "users.readstate", chat + "users.spacesettings",
	}, m.GetConnection().GetUse().GetScopes())
	assert.NotContains(t, m.GetConnection().GetUse().GetScopes(), chat+"spaces")
	assert.NotContains(t, m.GetConnection().GetUse().GetScopes(), chat+"messages")
	b := m.GetMcp()
	assert.Equal(t, "https://chatmcp.googleapis.com/mcp/v1", b.GetUrl())
	assert.Equal(t, manifest.McpElicitationForm, b.GetElicitation())
	assert.Equal(t, []string{manifest.McpIncludeAll}, b.GetInclude())
	assert.Empty(t, b.GetExclude())
	require.Len(t, m.GetActions(), 14, "every Chat tool is exposed")
	for _, a := range m.GetActions() {
		assertDerived(t, m, a)
		assert.Equal(t, manifest.ConfirmNever, a.GetConfirm(), "%s: Google confirms Chat writes itself", a.GetId())
		assert.NotEqual(t, a.GetMcpTool(), a.GetDisplayName(), "%s needs a display name", a.GetId())
		assert.NotContains(t, a.GetDisplayName(), "Google Chat", a.GetId())
	}
	assert.Equal(t, []string{
		"add_membership", "add_reaction", "create_conversation", "mark_as_read", "mark_as_unread",
		"remove_membership", "send_message", "update_membership", "update_notification_settings",
	}, writes(m))

	create := action(t, m, "create_conversation")
	vendor, ok := manifest.McpSnapshotTool(m, "create_conversation")
	require.True(t, ok)
	require.Contains(t, vendor.GetDescription(), "historyOn", "the curated override exists because of this")
	assert.Contains(t, create.GetDescription(), "Leave `historyOn` unset")
	assert.NotContains(t, create.GetDescription(), "update_conversation", "the server offers no such tool")
	assert.True(t, strings.HasSuffix(create.GetDescription(), declineGuidance))
}

// Workspace search asks only for read-only scopes, and none for Gmail: Gmail
// has its own connection, and the server searches only the products the token
// grants. Its one tool is a read, and its descriptions say mail is not
// searched.
func TestGoogleWorkspaceSearchManifest(t *testing.T) {
	m := builtinManifest(t, "google_workspace_search")
	assert.Equal(t, "google", m.GetConnection().GetUse().GetIntegration())
	const auth = "https://www.googleapis.com/auth/"
	scopes := m.GetConnection().GetUse().GetScopes()
	assert.ElementsMatch(t, []string{
		auth + "drive.readonly", auth + "calendar.readonly",
		auth + "chat.messages.readonly", auth + "chat.spaces.readonly", auth + "chat.memberships.readonly",
	}, scopes)
	for _, s := range scopes {
		assert.True(t, strings.HasSuffix(s, ".readonly"), "%s: search only reads", s)
		assert.NotContains(t, strings.ToLower(s), "mail", "%s: Gmail is its own connection", s)
	}
	b := m.GetMcp()
	assert.Equal(t, "https://workspacemcp.googleapis.com/mcp/v1", b.GetUrl())
	assert.Equal(t, []string{manifest.McpIncludeAll}, b.GetInclude())
	require.Len(t, m.GetActions(), 1)
	search := action(t, m, "search_corpus")
	assertDerived(t, m, search)
	assert.False(t, search.GetMutates())
	assert.Equal(t, "Search Workspace", search.GetDisplayName())
	assert.Contains(t, m.GetDescription(), "does not search Gmail")
	assert.Contains(t, search.GetDescription(), "does not search Gmail")
	assert.LessOrEqual(t, utf8.RuneCountInString(search.GetDescription()), manifest.MaxMcpToolDescription)
}

// Every product that connects through the shared Google grant routes to it,
// none asks the grant for a Gmail scope (Gmail keeps its own connection), and
// the google manifest's description names each of them.
func TestGoogleProductsConnectThroughTheSharedGrant(t *testing.T) {
	ms := catalog.MustBuiltin().Manifests()
	reg, err := connections.ProvidersFromCatalog(ms, func(id string) (string, string) {
		if id == "google" {
			return "google-client", "google-secret"
		}
		return "", ""
	})
	require.NoError(t, err)
	var consumers []string
	for _, m := range ms {
		if m.GetConnection().GetUse().GetIntegration() != "google" {
			continue
		}
		consumers = append(consumers, m.GetId())
		owner, use, ok := reg.Owner(m.GetId())
		require.True(t, ok, m.GetId())
		assert.Equal(t, "google", owner.ID, "%s connects (and calls back) as google", m.GetId())
		require.NotNil(t, use, m.GetId())
		assert.ElementsMatch(t, m.GetConnection().GetUse().GetScopes(), use.Scopes, m.GetId())
		for _, s := range use.Scopes {
			assert.NotContains(t, s, "gmail", "%s: Gmail has its own connection", m.GetId())
			assert.NotContains(t, s, "mail.google.com", "%s: Gmail has its own connection", m.GetId())
		}
		name := strings.TrimPrefix(m.GetDisplayName(), "Google ")
		assert.Contains(t, builtinManifest(t, "google").GetDescription(), name, "the google manifest's description names %s", m.GetId())
	}
	assert.ElementsMatch(t, []string{
		"google_drive", "google_docs", "google_slides", "google_tasks", "google_chat", "google_workspace_search",
	}, consumers)
}

// writes is the vendor names of m's mutating actions, sorted.
func writes(m *reliantv1.IntegrationManifest) []string {
	var out []string
	for _, a := range m.GetActions() {
		if a.GetMutates() {
			out = append(out, a.GetMcpTool())
		}
	}
	slices.Sort(out)
	return out
}

// Every curated write description in the MCP-backed manifests carries the
// decline guidance; a vendor description is left as the vendor wrote it.
func TestCuratedWriteDescriptionsEndWithTheDeclineGuidance(t *testing.T) {
	for _, m := range catalog.MustBuiltin().Manifests() {
		for name, o := range m.GetMcp().GetTools() {
			snap, _ := manifest.McpSnapshotTool(m, name)
			mutates := !snap.GetAnnotations().GetReadOnlyHint()
			if o.Mutates != nil {
				mutates = o.GetMutates()
			}
			if mutates && o.GetDescription() != "" {
				assert.True(t, strings.HasSuffix(o.GetDescription(), declineGuidance), "%s/%s", m.GetId(), name)
			}
		}
	}
}

// Docs is gated on the documents scope: a Google connection that granted
// Drive but not Docs leaves the Drive tools usable and hides the Docs tools,
// and a Docs call is refused as missing_scopes (allow access), never as a
// broken connection. The refs come from the real manifests; the resolver
// applies the scope rule the real one does (connections.MissingScopes over
// the grant), so this pins what the catalog declares.
func TestGoogleDocsIsGatedOnTheDocumentsScope(t *testing.T) {
	ms := catalog.MustBuiltin().Manifests()
	reg, err := connections.ProvidersFromCatalog(ms, func(id string) (string, string) {
		if id == "google" {
			return "google-client", "google-secret"
		}
		return "", ""
	})
	require.NoError(t, err)
	for id, want := range map[string]string{"google_docs": scopeDocs, "google_drive": scopeDrive} {
		owner, use, ok := reg.Owner(id)
		require.True(t, ok, id)
		assert.Equal(t, "google", owner.ID, "%s connects (and calls back) as google", id)
		assert.True(t, owner.OAuthAvailable(), "the shared client from RELIANT_OAUTH_GOOGLE_*")
		require.NotNil(t, use, id)
		assert.Equal(t, []string{want}, use.Scopes)
	}

	granted := []string{"openid", "https://www.googleapis.com/auth/userinfo.email", scopeDrive}
	missing := func(r connections.Ref) error {
		if r.Via == "" {
			return nil
		}
		if len(connections.MissingScopes(r.RequiredScopes.List(), granted)) > 0 {
			return &connections.Error{Code: connections.CodeFailedPrecondition, Reason: connections.ReasonMissingScopes, Message: "allow access"}
		}
		return nil
	}
	res := &connauth.MockResolver{
		ForCallFunc: func(_ context.Context, _ connections.CallSite, r connections.Ref) (*connections.Resolved, error) {
			if err := missing(r); err != nil {
				return nil, err
			}
			return nil, &connections.Error{Code: connections.CodeFailedPrecondition, Message: "not reached by this test"}
		},
		UsableFunc: func(_ context.Context, _ connections.CallSite, refs []connections.Ref) (map[connections.Ref]error, error) {
			out := map[connections.Ref]error{}
			for _, r := range refs {
				out[r] = missing(r)
			}
			return out, nil
		},
	}
	src := connauth.New(connauth.Deps{Resolver: res, Broker: connauth.NewBrokers().Get})
	docs, drive := builtinManifest(t, "google_docs"), builtinManifest(t, "google_drive")

	usable, err := src.UsableIntegrations(context.Background(), "run", map[string]*reliantv1.ConnectionSpec{
		"google_docs":  docs.GetConnection(),
		"google_drive": drive.GetConnection(),
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"google_drive": true}, usable, "the Docs tools stay hidden until documents is granted")
	assert.Contains(t, res.UsableCalls()[0].Refs, connections.Ref{IntegrationID: "google_docs", Via: "google", RequiredScopes: connections.NewScopes(scopeDocs)})

	_, err = src.Credential(context.Background(), httpaction.CredentialRequest{RunID: "run", IntegrationID: "google_docs", Connection: docs.GetConnection(), ServerPlaced: true})
	var ce *httpaction.CredentialError
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, httpaction.CodeFailedPrecondition, ce.Code)
	assert.Equal(t, connections.ReasonMissingScopes, ce.Reason)
}

// assertDerived checks what every action expanded from an mcp block shares.
func assertDerived(t *testing.T, m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec) {
	t.Helper()
	assert.True(t, manifest.AgentOnly(m, a), "%s/%s must be agent-only", m.GetId(), a.GetId())
	assert.Equal(t, manifest.McpExecutor, a.GetExecutor(), a.GetId())
	assert.Equal(t, manifest.PlacementServer, a.GetPlacement(), a.GetId())
	assert.True(t, a.GetTool().GetExpose(), a.GetId())
	assert.Equal(t, m.GetId()+"__"+a.GetMcpTool(), manifest.ToolName(m, a))
	props, _ := a.GetParams().AsMap()["properties"].(map[string]any)
	assert.Contains(t, props, "connection", "%s/%s takes the saved connection", m.GetId(), a.GetId())
	assert.Equal(t, "connection", a.GetParamOrder()[len(a.GetParamOrder())-1])
}

func action(t *testing.T, m *reliantv1.IntegrationManifest, id string) *reliantv1.ActionSpec {
	t.Helper()
	for _, a := range m.GetActions() {
		if a.GetId() == id {
			return a
		}
	}
	t.Fatalf("%s has no action %q", m.GetId(), id)
	return nil
}
