// Copyright (c) 2025 Reliant Labs

package secretrequests

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/connectiongrants"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/secretasks"
)

<<<<<<< HEAD
type fakeVersions struct{ asked []core.GrantPrincipal }

func (v *fakeVersions) WorkflowVersionOf(_ context.Context, p core.GrantPrincipal, _ string) (connectiongrants.WorkflowVersion, error) {
	v.asked = append(v.asked, p)
=======
type fakeVersions struct {
	asked  []core.GrantPrincipal
	onRead func()
}

func (v *fakeVersions) WorkflowVersionOf(_ context.Context, p core.GrantPrincipal, _ string) (connectiongrants.WorkflowVersion, error) {
	v.asked = append(v.asked, p)
	if v.onRead != nil {
		v.onRead()
	}
>>>>>>> refs/remotes/origin/main
	return connectiongrants.WorkflowVersion{Digest: digest, Ref: "crm-sync", Name: "CRM sync"}, nil
}

func declaredService(t *testing.T, f *fake) (*Service, *fakeVersions) {
	t.Helper()
	svc := newService(t, f)
	v := &fakeVersions{}
	svc.deps.Versions = v
	return svc, v
}

func declaredAsks() []secretasks.Ask {
	return []secretasks.Ask{
		{Name: "CP_READ", Environment: "reliant/prod", Kind: secretasks.KindMint, Scopes: []string{"deploy:read", "obs:read"}, TTLDays: 30, Hosts: []string{"api.reliantlabs.io"}},
		{Name: "ATTIO_KEY", Environment: "reliant/prod", Kind: secretasks.KindProvide, Hosts: []string{"api.attio.com"}, Reason: "CRM sync"},
		{Name: "SLACK", Environment: "reliant/prod", Kind: secretasks.KindGrant, Hosts: []string{"slack.com"}},
	}
}

// A saved workflow's asks are filed for its current version, each only if
// it is missing, with the kind, scopes and lifetime it declares; the cards
// name the tool call whose save filed them.
func TestFileDeclaredFilesEveryAskForTheCurrentVersion(t *testing.T) {
	f := newFake()
<<<<<<< HEAD
	f.drafts["wf-1"] = &core.WorkflowDraft{ID: "wf-1", UserID: "alice", Slug: "crm-sync"}
=======
	f.drafts["wf-1"] = &core.WorkflowDraft{ID: "wf-1", UserID: "alice", Slug: "crm-sync", Version: 1}
>>>>>>> refs/remotes/origin/main
	f.satisfied = map[string]bool{"SLACK": true}
	svc, v := declaredService(t, f)

	results, err := svc.FileDeclared(context.Background(), DeclaredInput{
		UserID: "alice", OrgID: "acme", ChatID: "chat-1", ProjectID: "proj-1",
<<<<<<< HEAD
		WorkflowID: "wf-1", ToolCallID: "toolu_1", Asks: declaredAsks(),
=======
		WorkflowID: "wf-1", SavedVersion: 1, ToolCallID: "toolu_1", Asks: declaredAsks(),
>>>>>>> refs/remotes/origin/main
	})
	require.NoError(t, err)
	require.Len(t, results, 3)
	require.Len(t, v.asked, 1, "the version is computed once")
	assert.Equal(t, core.WorkflowSourceAccount, v.asked[0].Source)

	require.Len(t, f.filed, 3)
	for _, in := range f.filed {
		assert.True(t, in.OnlyIfMissing)
		assert.Equal(t, digest, in.Principal.Digest)
		assert.Equal(t, "crm-sync", in.Principal.WorkflowName)
		assert.Equal(t, "wf-1", in.Principal.Ref)
	}
	assert.Equal(t, "mint", f.filed[0].Kind)
	assert.Equal(t, []string{"deploy:read", "obs:read"}, f.filed[0].Scopes)
	assert.EqualValues(t, 30, f.filed[0].TTLDays)
	assert.Equal(t, declaredReason, f.filed[0].Reason, "a declaration without a reason gets one")
	assert.Equal(t, "provide", f.filed[1].Kind)
	assert.Equal(t, "CRM sync", f.filed[1].Reason)

	assert.True(t, results[0].Filed.Created)
	assert.True(t, results[2].Filed.Satisfied, "an ask the workflow already has files nothing")
	assert.Empty(t, results[2].Filed.RequestID)

	require.Len(t, f.cards, 2, "a satisfied ask raises no card")
	for _, a := range f.cards {
		meta := a.SecretRequestCard()
		require.NotNil(t, meta)
		assert.Equal(t, "toolu_1", meta.ToolCallID)
		if meta.SecretName == "CP_READ" {
			assert.Equal(t, "mint", meta.RequestKind)
			assert.Equal(t, []string{"deploy:read", "obs:read"}, meta.Scopes)
			assert.Equal(t, "30d", meta.TTL)
			assert.Contains(t, a.Title, "Mints: a token with deploy:read, obs:read, replaced every 30d")
		} else {
			assert.Equal(t, "provide", meta.RequestKind)
			assert.Contains(t, a.Title, "Value: typed by the approver")
		}
	}
}

<<<<<<< HEAD
=======
// An update after the approved save must not inherit that save's tool-call
// approval, whether it lands before filing or during version resolution.
func TestFileDeclaredRefusesAnUpdateAfterTheApprovedSave(t *testing.T) {
	for _, duringRead := range []bool{false, true} {
		t.Run(map[bool]string{false: "before filing", true: "during version read"}[duringRead], func(t *testing.T) {
			f := newFake()
			f.drafts["wf-1"] = &core.WorkflowDraft{ID: "wf-1", UserID: "alice", Slug: "crm-sync", Version: 1}
			svc, v := declaredService(t, f)
			update := func() { f.drafts["wf-1"].Version = 2 }
			if duringRead {
				v.onRead = update
			} else {
				update()
			}
			results, err := svc.FileDeclared(context.Background(), DeclaredInput{
				UserID: "alice", OrgID: "acme", ProjectID: "proj-1",
				WorkflowID: "wf-1", SavedVersion: 1, ToolCallID: "approved-call", Asks: declaredAsks(),
			})
			require.ErrorContains(t, err, "changed after the approved save")
			assert.Empty(t, results)
			assert.Empty(t, f.filed)
			assert.Empty(t, f.cards)
		})
	}
}

func TestFileDeclaredRequiresTheApprovedSavedVersion(t *testing.T) {
	f := newFake()
	svc, _ := declaredService(t, f)
	_, err := svc.FileDeclared(context.Background(), DeclaredInput{
		UserID: "alice", OrgID: "acme", WorkflowID: "wf-1", ToolCallID: "approved-call", Asks: declaredAsks(),
	})
	require.ErrorContains(t, err, "must name its saved version")
	assert.Empty(t, f.filed)
}

>>>>>>> refs/remotes/origin/main
// Another person's saved workflow is not found before anything is filed.
func TestFileDeclaredOnlyForTheCallersOwnWorkflow(t *testing.T) {
	f := newFake()
	f.drafts["wf-1"] = &core.WorkflowDraft{ID: "wf-1", UserID: "bob", Slug: "crm-sync"}
	svc, _ := declaredService(t, f)
	_, err := svc.FileDeclared(context.Background(), DeclaredInput{UserID: "alice", OrgID: "acme", WorkflowID: "wf-1", Asks: declaredAsks()})
	require.Error(t, err)
	assert.Empty(t, f.filed)
}

// Enabled from its page there is no chat: the cards have none (the Inbox
// lists them by organization), and no chat feed is written.
func TestFileDeclaredWithNoChatRaisesChatlessCards(t *testing.T) {
	f := newFake()
<<<<<<< HEAD
	f.drafts["wf-1"] = &core.WorkflowDraft{ID: "wf-1", UserID: "alice", Slug: "crm-sync"}
=======
	f.drafts["wf-1"] = &core.WorkflowDraft{ID: "wf-1", UserID: "alice", Slug: "crm-sync", Version: 1}
>>>>>>> refs/remotes/origin/main
	svc, _ := declaredService(t, f)
	results, err := svc.FileDeclared(context.Background(), DeclaredInput{
		UserID: "alice", OrgID: "acme", ProjectID: "proj-1", WorkflowSlug: "crm-sync", Asks: declaredAsks()[:1],
	})
	require.NoError(t, err)
	require.NoError(t, results[0].Err)
	require.Len(t, f.cards, 1)
	for _, a := range f.cards {
		assert.Empty(t, a.ChatID)
	}
	assert.Empty(t, f.updates, "a card with no chat has no feed")
	pending, err := svc.Pending(context.Background(), []string{"acme"})
	require.NoError(t, err)
	assert.Len(t, pending, 1, "the admins' Inbox lists it")
}
