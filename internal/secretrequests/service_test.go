// Copyright (c) 2025 Reliant Labs

package secretrequests

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/approvalkind"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/stepsecrets"
)

var now = time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

const digest = "wfc1:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// fake is every collaborator, in memory.
type fake struct {
	mints    []accesstokenclient.MintRequest
	filed    []controlplane.CredentialRequestInput
	tokens   []string
	requests map[string]controlplane.CredentialRequest // by identity
	byID     map[string]controlplane.CredentialRequest
	notified []controlplane.OrgCredentialRequestedNotice
	cards    map[string]*core.Approval // by id
	updates  []map[string]any
	runs     map[string]*core.Workflow
	chats    map[string]*core.Chat
	sources  map[string]*db.RunWorkflowSource
	drafts   map[string]*core.WorkflowDraft
	admins   map[string]bool // user\x00org
<<<<<<< HEAD
	// satisfied names the secrets an OnlyIfMissing ask already has.
	satisfied map[string]bool
=======
>>>>>>> refs/remotes/origin/main
}

func newFake() *fake {
	return &fake{
		requests: map[string]controlplane.CredentialRequest{}, byID: map[string]controlplane.CredentialRequest{},
		cards: map[string]*core.Approval{}, runs: map[string]*core.Workflow{}, chats: map[string]*core.Chat{},
		sources: map[string]*db.RunWorkflowSource{}, drafts: map[string]*core.WorkflowDraft{}, admins: map[string]bool{},
	}
}

func (f *fake) MintForUser(_ context.Context, r accesstokenclient.MintRequest) (accesstokenclient.Minted, error) {
	f.mints = append(f.mints, r)
	return accesstokenclient.Minted{Plaintext: "rlat_for_" + r.UserID + "_" + r.OrgID}, nil
}

func (f *fake) RequestCredential(_ context.Context, token string, in controlplane.CredentialRequestInput) (controlplane.CredentialRequest, bool, error) {
	f.filed = append(f.filed, in)
	f.tokens = append(f.tokens, token)
<<<<<<< HEAD
	if in.OnlyIfMissing && f.satisfied[in.SecretName] {
		return controlplane.CredentialRequest{}, false, controlplane.ErrCredentialSatisfied
	}
=======
>>>>>>> refs/remotes/origin/main
	key := in.EnvironmentRef + "|" + in.SecretName + "|" + in.Principal.Source + "|" + in.Principal.Ref + "|" + in.Principal.Digest
	if r, ok := f.requests[key]; ok {
		return r, false, nil
	}
	r := controlplane.CredentialRequest{
<<<<<<< HEAD
		ID: "cr-" + string(rune('a'+len(f.requests))), EnvironmentID: "env-1", SecretName: in.SecretName, Kind: kindOr(in.Kind),
		Scopes: in.Scopes, TTLDays: in.TTLDays,
=======
		ID: "cr-" + string(rune('a'+len(f.requests))), EnvironmentID: "env-1", SecretName: in.SecretName, Kind: "grant",
>>>>>>> refs/remotes/origin/main
		Principal: in.Principal, Reason: in.Reason, Status: "pending", CreatedAt: now, ExpiresAt: now.Add(7 * 24 * time.Hour),
	}
	f.requests[key], f.byID[r.ID] = r, r
	return r, true, nil
}

func (f *fake) GetCredentialRequest(_ context.Context, _, _, id string) (controlplane.CredentialRequest, error) {
	r, ok := f.byID[id]
	if !ok {
		return r, controlplane.ErrCredentialRequestNotFound
	}
	return r, nil
}

func (f *fake) NotifyOrgCredentialRequested(_ context.Context, n controlplane.OrgCredentialRequestedNotice) (bool, error) {
	f.notified = append(f.notified, n)
	return false, nil
}

func (f *fake) CreateApproval(_ context.Context, a *core.Approval) error {
	f.cards[a.ID] = a
	return nil
}

func (f *fake) UpdateApprovalStatus(_ context.Context, id string, status int32, denial, _ *string, metadata *string) error {
	a := f.cards[id]
	a.Status, a.DenialReason, a.Metadata = status, denial, metadata
	return nil
}

func (f *fake) UpdateChatUnread(context.Context, string, bool, string) error { return nil }

func (f *fake) CreateChatUpdate(_ context.Context, _ string, _ reliantv1.ChatUpdateType, _ string, data string) error {
	var m map[string]any
	_ = json.Unmarshal([]byte(data), &m)
	f.updates = append(f.updates, m)
	return nil
}

func (f *fake) GetApproval(_ context.Context, id string) (*core.Approval, error) {
	return f.cards[id], nil
}

func (f *fake) GetApprovalByEntityID(_ context.Context, entity string) (*core.Approval, error) {
	for _, a := range f.cards {
		if a.EntityID == entity {
			return a, nil
		}
	}
	return nil, nil
}

func (f *fake) ListPendingSecretRequestCards(_ context.Context, orgIDs []string, _ int) ([]*core.Approval, error) {
	var out []*core.Approval
	for _, a := range f.cards {
		c := a.SecretRequestCard()
		for _, o := range orgIDs {
			if c != nil && c.OrgID == o && a.Status == int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING) {
				out = append(out, a)
			}
		}
	}
	return out, nil
}

func (f *fake) RunTx(ctx context.Context, _ orm.TxPolicy, fn func(context.Context) error) error {
	return fn(ctx)
}

func (f *fake) LoadWorkflow(_ context.Context, id string) (*core.Workflow, error) {
	return f.runs[id], nil
}
func (f *fake) GetChat(_ context.Context, id string) (*core.Chat, error) { return f.chats[id], nil }
func (f *fake) GetRunWorkflowSource(_ context.Context, id string) (*db.RunWorkflowSource, error) {
	return f.sources[id], nil
}
func (f *fake) LoadWorkflowDraft(_ context.Context, id string) (*core.WorkflowDraft, error) {
	return f.drafts[id], nil
}
func (f *fake) FindWorkflowDraftBySlug(_ context.Context, userID, slug string) (*core.WorkflowDraft, error) {
	for _, d := range f.drafts {
		if d.UserID == userID && d.Slug == slug {
			return d, nil
		}
	}
	return nil, nil
}

func (f *fake) orgAdmin(_ context.Context, userID, orgID string) error {
	if f.admins[userID+"\x00"+orgID] {
		return nil
	}
	return authz.ErrNotOrgAdmin
}

func newService(t *testing.T, f *fake) *Service {
	t.Helper()
	svc, err := New(Deps{
		Minter: f, ControlPlane: f, Cards: f, Approvals: f, Tx: f, Runs: f, Chats: f, Sources: f, Drafts: f,
		OrgAdmin: f.orgAdmin, Now: func() time.Time { return now },
	})
	require.NoError(t, err)
	return svc
}

func projectFile() FileInput {
	return FileInput{
		UserID: "alice", OrgID: "acme", ChatID: "chat-1", ProjectID: "proj-1",
		Environment: "reliant/prod", SecretName: "ATTIO_SECRET",
		Workflow:     core.GrantPrincipal{Kind: core.GrantPrincipalWorkflow, Source: core.WorkflowSourceProject, ProjectID: "proj-1", Path: ".reliant/workflows/crm-sync.yaml", Digest: digest},
		WorkflowName: "crm-sync", Hosts: []string{"API.Attio.com", "api.attio.com."}, Reason: "CRM sync",
	}
}

// Filing mints a short-lived token for the person in their org, files the
// request there with the normalized hosts, raises one card the chat's roles
// cannot decide, and asks control-plane to email the admins.
func TestFileFilesAsThePersonAndRaisesOneCard(t *testing.T) {
	f := newFake()
	svc := newService(t, f)

	filed, err := svc.File(context.Background(), projectFile())
	require.NoError(t, err)
	assert.True(t, filed.Created)

	require.Len(t, f.mints, 1)
	m := f.mints[0]
	assert.Equal(t, "alice", m.UserID)
	assert.Equal(t, "acme", m.OrgID)
	assert.True(t, m.Rotate)
	require.NotNil(t, m.ExpiresAt)
	assert.Equal(t, now.Add(filerTokenTTL), *m.ExpiresAt)
	assert.Equal(t, "rlat_for_alice_acme", f.tokens[0])

	in := f.filed[0]
	assert.Equal(t, "reliant/prod", in.EnvironmentRef)
	assert.Equal(t, controlplane.CredentialPrincipal{
		ProjectID: "proj-1", WorkflowName: "crm-sync", Source: "project", Ref: ".reliant/workflows/crm-sync.yaml",
		Digest: digest, Hosts: []string{"api.attio.com"},
	}, in.Principal)

	require.Len(t, f.cards, 1)
	var card *core.Approval
	for _, a := range f.cards {
		card = a
	}
	assert.Equal(t, core.SecretRequestCardEntityPrefix+filed.RequestID, card.EntityID)
	require.NotNil(t, card.MinRole)
	assert.Equal(t, approvalkind.OrgAdmin, approvalkind.Stored(card.MinRole))
	assert.True(t, card.IsInformational())
	meta := card.SecretRequestCard()
	require.NotNil(t, meta)
	assert.Equal(t, "acme", meta.OrgID)
	assert.Equal(t, []string{"api.attio.com"}, meta.Hosts)
	assert.Contains(t, card.Title, "Sent only to: api.attio.com")

	assert.Equal(t, []controlplane.OrgCredentialRequestedNotice{{OrgID: "acme", RequestID: filed.RequestID}}, f.notified)
	require.Len(t, f.updates, 1)
	assert.Equal(t, "pending", f.updates[0]["status"])
	assert.NotNil(t, f.updates[0]["secret_request"])
}

// Filing the same ask again finds the pending request: no second card, no
// second email.
func TestFileAgainFindsThePendingRequest(t *testing.T) {
	f := newFake()
	svc := newService(t, f)
	first, err := svc.File(context.Background(), projectFile())
	require.NoError(t, err)
	again, err := svc.File(context.Background(), projectFile())
	require.NoError(t, err)
	assert.False(t, again.Created)
	assert.Equal(t, first.RequestID, again.RequestID)
	assert.Len(t, f.cards, 1)
	assert.Len(t, f.notified, 1)
}

func TestFileRefusesAnIncompleteAsk(t *testing.T) {
	for name, mutate := range map[string]func(*FileInput){
		"no org":         func(in *FileInput) { in.OrgID = "" },
		"no hosts":       func(in *FileInput) { in.Hosts = nil },
		"wildcard host":  func(in *FileInput) { in.Hosts = []string{"*.attio.com"} },
		"bad secret":     func(in *FileInput) { in.SecretName = "attio-secret!" },
		"bad env":        func(in *FileInput) { in.Environment = "reliant prod" },
		"no workflow":    func(in *FileInput) { in.Workflow = core.GrantPrincipal{} },
		"no run name":    func(in *FileInput) { in.WorkflowName = "" },
		"reason too big": func(in *FileInput) { in.Reason = string(make([]byte, maxReason+1)) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake()
			in := projectFile()
			mutate(&in)
			_, err := newService(t, f).File(context.Background(), in)
			require.Error(t, err)
			assert.Empty(t, f.filed, "nothing reaches control-plane")
			assert.Empty(t, f.mints)
		})
	}
}

func refusedRun(f *fake, source db.RunRootDefinition) {
	owner, org := "alice", "acme"
	f.runs["run-1"] = &core.Workflow{ChatID: "chat-1", WorkflowName: "crm-sync", OwnerUserID: &owner, OrgID: &org}
	f.chats["chat-1"] = &core.Chat{ID: "chat-1", ProjectID: "proj-1", UserID: owner}
	f.sources["run-1"] = &db.RunWorkflowSource{Root: source}
}

// A refused step files one request per workflow version: the run's own
// recorded source and digest, the refused ref and the step's host, as the
// run's owner, with the card in the run's chat.
func TestFileRefusalFilesOneRequestPerVersion(t *testing.T) {
	f := newFake()
	refusedRun(f, db.RunRootDefinition{Ref: "crm-sync", Source: "project", Path: ".reliant/workflows/crm-sync.yaml", ClosureDigest: digest})
	svc := newService(t, f)
	ref := stepsecrets.Ref{Environment: "reliant/prod", Name: "ATTIO_SECRET"}

	id, err := svc.FileRefusedSecret(context.Background(), "run-1", ref, "api.attio.com")
	require.NoError(t, err)
	again, err := svc.FileRefusedSecret(context.Background(), "run-1", ref, "api.attio.com")
	require.NoError(t, err)
	assert.Equal(t, id, again)
	assert.Len(t, f.requests, 1)
	assert.Len(t, f.cards, 1)
	assert.Len(t, f.notified, 1)
	in := f.filed[0]
	assert.Equal(t, "project", in.Principal.Source)
	assert.Equal(t, ".reliant/workflows/crm-sync.yaml", in.Principal.Ref)
	assert.Equal(t, digest, in.Principal.Digest)
	assert.Equal(t, "crm-sync", in.Principal.WorkflowName)
	assert.Equal(t, "proj-1", in.Principal.ProjectID)
	assert.Equal(t, "run-1", in.RunID)
	assert.Equal(t, "alice", f.mints[0].UserID)

	// A later version is a new request.
	f.sources["run-1"].Root.ClosureDigest = "wfc1:ffff456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	_, err = svc.FileRefusedSecret(context.Background(), "run-1", ref, "api.attio.com")
	require.NoError(t, err)
	assert.Len(t, f.requests, 2)
}

func TestFileRefusalOfAnAccountWorkflowNamesItsDraft(t *testing.T) {
	f := newFake()
	refusedRun(f, db.RunRootDefinition{Ref: "CRM Sync", Source: "user", ClosureDigest: digest})
	f.drafts["draft-1"] = &core.WorkflowDraft{ID: "draft-1", UserID: "alice", Slug: "crm-sync"}
	_, err := newService(t, f).FileRefusedSecret(context.Background(), "run-1", stepsecrets.Ref{Environment: "reliant/prod", Name: "ATTIO_SECRET"}, "api.attio.com")
	require.NoError(t, err)
	assert.Equal(t, "account", f.filed[0].Principal.Source)
	assert.Equal(t, "draft-1", f.filed[0].Principal.Ref)
}

func TestFileRefusalFilesNothingItCannotBind(t *testing.T) {
	for name, src := range map[string]db.RunRootDefinition{
		"builtin":   {Ref: "agent", Source: "builtin", ClosureDigest: digest},
		"no digest": {Ref: "crm-sync", Source: "project", Path: "a.yaml"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake()
			refusedRun(f, src)
			_, err := newService(t, f).FileRefusedSecret(context.Background(), "run-1", stepsecrets.Ref{Environment: "reliant/prod", Name: "X"}, "api.attio.com")
			assert.ErrorIs(t, err, ErrNotRequestable)
			assert.Empty(t, f.filed)
		})
	}
}

// person is a signed-in person's context: what may decide an approval.
func person() context.Context {
	return auth.WithCredential(context.Background(), auth.CredentialSession)
}

func filedCard(t *testing.T, f *fake, svc *Service) (*core.Approval, string) {
	t.Helper()
	filed, err := svc.File(context.Background(), projectFile())
	require.NoError(t, err)
	for _, a := range f.cards {
		return a, filed.RequestID
	}
	t.Fatal("no card")
	return nil, ""
}

// Approve or Deny closes the card to control-plane's state, never to what the
// caller asks: a request still pending there is refused.
func TestReconcileClosesTheCardToControlPlanesState(t *testing.T) {
	for name, tc := range map[string]struct {
		status     string
		approve    bool
		wantStatus reliantv1.ApprovalStatus
		wantErr    string
	}{
		"still pending, approve":        {status: "pending", approve: true, wantErr: ReasonStillPending},
		"still pending, deny":           {status: "pending", approve: false, wantErr: ReasonStillPending},
		"approved there":                {status: "approved", approve: true, wantStatus: reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED},
		"denied there, approve pressed": {status: "denied", approve: true, wantStatus: reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED},
		"expired":                       {status: "expired", approve: false, wantStatus: reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED},
		"cancelled":                     {status: "cancelled", approve: false, wantStatus: reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake()
			f.admins["adam\x00acme"] = true
			svc := newService(t, f)
			card, id := filedCard(t, f, svc)
			r := f.byID[id]
			r.Status, r.DecidedBy = tc.status, "adam"
			f.byID[id] = r

			handled, err := svc.Reconcile(person(), "adam", card.ID, tc.approve)
			assert.True(t, handled)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Equal(t, connectCode(err), "failed_precondition")
				assert.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, reliantv1.ApprovalStatus(card.Status))
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantStatus, reliantv1.ApprovalStatus(card.Status))
			meta := card.SecretRequestCard()
			assert.Equal(t, tc.status, meta.Outcome)
			assert.Equal(t, "adam", meta.DecidedBy)
			// Read back as the person who filed it.
			assert.Equal(t, "alice", f.mints[len(f.mints)-1].UserID)
		})
	}
}

func TestReconcileIsAnOrgAdminsAsAPerson(t *testing.T) {
	f := newFake()
	svc := newService(t, f)
	card, _ := filedCard(t, f, svc)

	// A credential software can hold is not this path's: the caller's own
	// resolve path refuses it.
	machine := auth.WithCredential(context.Background(), auth.CredentialAccessToken)
	handled, err := svc.Reconcile(machine, "adam", card.ID, true)
	assert.False(t, handled)
	assert.NoError(t, err)

	// The chat's owner, not an admin of the org, learns nothing.
	handled, err = svc.Reconcile(person(), "alice", card.ID, true)
	assert.True(t, handled)
	assert.True(t, svcerr.IsNotFound(err))

	// Not a secret-request card: not handled.
	f.cards["other"] = &core.Approval{ID: "other", EntityID: "tool:1"}
	handled, err = svc.Reconcile(person(), "adam", "other", true)
	assert.False(t, handled)
	assert.NoError(t, err)
}

func TestPendingLeavesOutExpiredCards(t *testing.T) {
	f := newFake()
	svc := newService(t, f)
	_, _ = filedCard(t, f, svc)
	got, err := svc.Pending(context.Background(), []string{"acme"})
	require.NoError(t, err)
	assert.Len(t, got, 1)

	later := now.Add(8 * 24 * time.Hour)
	svc.deps.Now = func() time.Time { return later }
	got, err = svc.Pending(context.Background(), []string{"acme"})
	require.NoError(t, err)
	assert.Empty(t, got)

	got, err = svc.Pending(context.Background(), []string{"globex"})
	require.NoError(t, err)
	assert.Empty(t, got)
}

func connectCode(err error) string { return svcerr.Code(err).String() }
<<<<<<< HEAD

func kindOr(k string) string {
	if k == "" {
		return "grant"
	}
	return k
}
=======
>>>>>>> refs/remotes/origin/main
