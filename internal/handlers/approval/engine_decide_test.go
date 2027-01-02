// Copyright (c) 2026 Reliant Labs
package approval

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/config"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/authn"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/approvalwrite"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/endusers"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
	workflowpkg "github.com/reliant-labs/reliant/internal/workflow"
)

// Reliant Engine's human in the loop (dev-docs/design/reliant-engine.md §4.4,
// D4), against a real database and the real token authority's rules: only an
// end user's session token decides through Engine, only its own end user's
// approvals, idempotently; and `approval.decider: org_member` lets a live
// member of the run's org decide in the app, for that run only.

const (
	acme   = "acme"
	globex = "globex"
	svcA   = "svc-acme"   // acme's app (its service account)
	svcG   = "svc-globex" // globex's app
)

// members is a Membership: org → user → member. A user an org does not list
// is no member of it (a removed member, or one of another org).
type members map[string]map[string]bool

func (m members) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	return m[orgID][userID], true, nil
}

var orgs = members{
	acme:   {svcA: true, "member-1": true, "removed": false},
	globex: {svcG: true, "outsider": true},
}

type engineFixture struct {
	repo      *db.TestDB
	svc       *Service
	temporal  *mockTemporalSignalClient
	authority *tokenauthority.Memory
	acmeKey   tokenauthority.Minted
	globexKey tokenauthority.Minted
	// euA and euB are acme's end users; euG globex's.
	euA, euB, euG string
}

func newEngineFixture(t *testing.T) *engineFixture {
	t.Helper()
	f := &engineFixture{repo: db.NewTestRepo(t), temporal: &mockTemporalSignalClient{}, authority: tokenauthority.NewMemory()}
	pause := workflowpkg.NewPauseService(workflowpkg.PauseServiceDeps{Temporal: f.temporal, Store: rowreads.WithRepo(f.repo), Workflows: store.NewWorkflowExtStore(f.repo.ORM())})
	f.svc = NewTestApproval(t, WithApprovalDeps(Deps{
		Logger: slog.Default(), Config: &config.Config{}, Connections: &MockProposalConnections{},
		Repo: rowreads.WithRepo(f.repo), ApprovalWrites: approvalwrite.NewFromRepo(f.repo, db.ChatActivity(f.repo)), Approvals: store.NewApprovalExtStore(f.repo.ORM()), Deliveries: store.NewApprovalDecisionDeliveryExtStore(f.repo.ORM()), Chats: store.NewChatExtStore(f.repo.ORM()),
		Signals: pause, Deciders: store.NewWorkflowExtStore(f.repo.ORM()),
	}))
	var err error
	f.acmeKey, err = tokenauthority.MintMemoryServiceAccountKey(f.authority, acme, svcA, fat.ScopeRunsStart, fat.ScopeRunsRead)
	require.NoError(t, err)
	f.globexKey, err = tokenauthority.MintMemoryServiceAccountKey(f.authority, globex, svcG, fat.ScopeRunsStart, fat.ScopeRunsRead)
	require.NoError(t, err)
	users := endusers.New(endusers.Deps{Store: store.NewEngineEndUserExtStore(f.repo.ORM())})
	resolve := func(org, ext string) string {
		eu, err := users.Resolve(context.Background(), org, ext)
		require.NoError(t, err)
		return eu.ID
	}
	f.euA, f.euB, f.euG = resolve(acme, "cust-a"), resolve(acme, "cust-b"), resolve(globex, "cust-g")
	return f
}

// run is a run of app owner in org for endUser ("" for none) whose root
// recorded decider (nil: no workflow source at all), waiting on one pending
// approval. It returns the approval's id and the run's.
func (f *engineFixture) run(t *testing.T, owner, org, endUser string, decider *string) (approvalID, runID string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	projectID, chatID, runID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	require.NoError(t, rowreads.Of(f.repo).CreateProject(ctx, &db.Project{ID: projectID, UserID: owner, Name: "p", Path: "/tmp/" + projectID, CreatedAt: now, UpdatedAt: now, LastActive: now}))
	chat := &db.Chat{ID: chatID, Title: "run", ProjectID: projectID, UserID: owner, OrgID: &org, CreatedAt: now, UpdatedAt: now}
	if endUser != "" {
		chat.EndUserID = &endUser
	}
	require.NoError(t, rowreads.Of(f.repo).CreateChat(ctx, chat))
	require.NoError(t, rowreads.WorkflowsOf(f.repo).CreateWorkflow(ctx, &db.Workflow{ID: runID, ChatID: chatID, WorkflowName: "wf", Thread: "/", Status: db.Active()}))
	if decider != nil {
		src, err := db.RunWorkflowSource{
			Kind: db.RunSourceNone, Root: db.RunRootDefinition{Ref: "wf", Source: "user"}, ApprovalDecider: *decider,
		}.Encode()
		require.NoError(t, err)
		_, err = store.RecordWorkflowSource(ctx, f.repo.ORM(), runID, src)
		require.NoError(t, err)
	}
	approvalID = uuid.NewString()
	require.NoError(t, approvalwrite.NewFromRepo(f.repo, db.ChatActivity(f.repo)).CreateApproval(ctx, &db.Approval{
		ID: approvalID, ChatID: chatID, ApprovalType: int32(reliantv1.ApprovalType_APPROVAL_TYPE_WORKFLOW_STEP),
		EntityID: runID + ":gate:" + approvalID, Status: int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING),
		Title: "Send the refund?", TemporalWorkflowID: runID, CreatedAt: now,
	}))
	return approvalID, runID
}

func decider(d string) *string { return &d }

// endUser is the context the API's interceptor leaves for an end-user
// session token of key's app, bound to endUserID: introspected by the
// authority, verified and bound (the binding, the credential org, the
// service account).
func (f *engineFixture) endUser(t *testing.T, key tokenauthority.Minted, org, endUserID string) context.Context {
	t.Helper()
	s, err := f.authority.ExchangeEndUserSessionToken(context.Background(), tokenauthority.EndUserSessionRequest{
		SubjectTokenID: key.TokenID, OrgID: org, EndUserID: endUserID,
		Scopes: []fat.Scope{fat.ScopeRunsRead, fat.ScopeApprovalsDecide, fat.ScopeQuestionsAnswer},
	})
	require.NoError(t, err)
	return f.bearer(t, s.Plaintext)
}

func (f *engineFixture) bearer(t *testing.T, plaintext string) context.Context {
	t.Helper()
	claims, p, err := auth.ClaimsForAccessToken(context.Background(), f.authority, plaintext)
	require.NoError(t, err)
	ctx := auth.VerifiedAccessToken(claims, p, authn.ChannelAuthorization).Bind(context.Background())
	return authz.WithMembership(ctx, orgs)
}

// person is userID signed in to the Reliant app (a session RequireApprovalDecider admits).
func person(userID string) context.Context {
	ctx := auth.WithCredential(auth.WithUser(context.Background(), userID, "authenticated", ""), auth.CredentialSession)
	return authz.WithMembership(ctx, orgs)
}

func (f *engineFixture) status(t *testing.T, approvalID string) reliantv1.ApprovalStatus {
	t.Helper()
	a, err := store.NewApprovalExtStore(f.repo.ORM()).GetApproval(context.Background(), approvalID)
	require.NoError(t, err)
	return reliantv1.ApprovalStatus(a.Status)
}

func requireReason(t *testing.T, err error, code connect.Code, reason string) {
	t.Helper()
	require.Error(t, err)
	require.Equal(t, code, svcerr.Code(err), "%v", err)
	if reason != "" {
		got, _ := svcerr.ReasonOf(err)
		require.Equal(t, reason, got, "%v", err)
	}
}

// D4: the app key NEVER decides, through Engine or reliant.v1, and neither
// does a person's credential through Engine. Nothing is written.
func TestEngineAppKeyCanNeverDecide(t *testing.T) {
	f := newEngineFixture(t)
	approvalID, _ := f.run(t, svcA, acme, f.euA, decider(""))

	appKey := f.bearer(t, f.acmeKey.Plaintext)
	_, _, err := f.svc.DecideAsEndUser(appKey, approvalID, true, "", "")
	requireReason(t, err, connect.CodePermissionDenied, auth.ReasonEndUserSessionRequired)
	_, err = f.svc.Approve(appKey, connect.NewRequest(&reliantv1.ApproveRequest{RequestId: approvalID}))
	requireReason(t, err, connect.CodePermissionDenied, "")

	_, _, err = f.svc.DecideAsEndUser(person("member-1"), approvalID, true, "", "")
	requireReason(t, err, connect.CodePermissionDenied, auth.ReasonEndUserSessionRequired)

	// reliant.v1's rule is unchanged: an end-user session never decides there.
	_, err = f.svc.Approve(f.endUser(t, f.acmeKey, acme, f.euA), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: approvalID}))
	requireReason(t, err, connect.CodePermissionDenied, "")

	require.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, f.status(t, approvalID))
	require.Zero(t, f.temporal.signalCalls)
}

// End user A cannot decide end user B's approval, nor one of the app's own
// runs: NotFound, so the approval's existence is not disclosed.
func TestEndUserCannotDecideAnotherEndUsersApproval(t *testing.T) {
	f := newEngineFixture(t)
	ofB, _ := f.run(t, svcA, acme, f.euB, decider(""))
	ofApp, _ := f.run(t, svcA, acme, "", decider(""))

	a := f.endUser(t, f.acmeKey, acme, f.euA)
	for _, id := range []string{ofB, ofApp} {
		_, _, err := f.svc.DecideAsEndUser(a, id, true, "", "")
		requireReason(t, err, connect.CodeNotFound, "")
		require.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, f.status(t, id))
	}
	_, _, err := f.svc.DecideAsEndUser(a, uuid.NewString(), true, "", "")
	requireReason(t, err, connect.CodeNotFound, "")
	require.Zero(t, f.temporal.signalCalls)
}

// An end user of another org cannot decide this org's approval.
func TestCrossOrgEngineDecisionFails(t *testing.T) {
	f := newEngineFixture(t)
	approvalID, _ := f.run(t, svcA, acme, f.euA, decider(""))

	g := f.endUser(t, f.globexKey, globex, f.euG)
	_, _, err := f.svc.DecideAsEndUser(g, approvalID, true, "", "")
	requireReason(t, err, connect.CodeNotFound, "")
	require.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, f.status(t, approvalID))
}

// A session token that has expired is not live: the authority refuses it, so
// no request carrying it is ever authenticated.
func TestExpiredEndUserSessionCannotDecide(t *testing.T) {
	f := newEngineFixture(t)
	now := time.Now()
	tokenauthority.SetMemoryClock(f.authority, func() time.Time { return now })
	s, err := f.authority.ExchangeEndUserSessionToken(context.Background(), tokenauthority.EndUserSessionRequest{
		SubjectTokenID: f.acmeKey.TokenID, OrgID: acme, EndUserID: f.euA,
		Scopes: []fat.Scope{fat.ScopeApprovalsDecide}, TTL: time.Minute,
	})
	require.NoError(t, err)
	_, _, err = auth.ClaimsForAccessToken(context.Background(), f.authority, s.Plaintext)
	require.NoError(t, err, "live within its lifetime")

	now = now.Add(time.Minute + time.Second)
	_, _, err = auth.ClaimsForAccessToken(context.Background(), f.authority, s.Plaintext)
	require.ErrorContains(t, err, "not live")
}

// The end user decides their own approval once; the run is signalled exactly
// as for a decision in the app, and the decision is recorded as "end user U
// via app A". Deciding it again the same way replays the record and signals
// nothing; deciding it differently is refused.
func TestEndUserDecisionIsIdempotentAndFinal(t *testing.T) {
	f := newEngineFixture(t)
	approvalID, runID := f.run(t, svcA, acme, f.euA, decider(""))
	a := f.endUser(t, f.acmeKey, acme, f.euA)

	at, replayed, err := f.svc.DecideAsEndUser(a, approvalID, true, "looks right", "key-1")
	require.NoError(t, err)
	require.False(t, replayed)
	require.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED, f.status(t, approvalID))
	require.Equal(t, 1, f.temporal.signalCalls)
	require.Equal(t, runID, f.temporal.signalWorkflowID)
	require.Equal(t, "signal.approval."+approvalID, f.temporal.signalName)
	require.Equal(t, "approved", f.temporal.signalArg.(map[string]interface{})["status"])

	stored, err := store.NewApprovalExtStore(f.repo.ORM()).GetApproval(context.Background(), approvalID)
	require.NoError(t, err)
	rec, ok := recordedEngineDecision(stored)
	require.True(t, ok)
	require.Equal(t, EngineDecision{EndUserID: f.euA, AppUserID: svcA, Approved: true, Comment: "looks right", IdempotencyKey: "key-1", DecidedAt: rec.DecidedAt}, rec)

	// The same decision again, with or without its key: the record, replayed.
	for _, key := range []string{"key-1", "key-2", ""} {
		again, replayed, err := f.svc.DecideAsEndUser(a, approvalID, true, "looks right", key)
		require.NoError(t, err, key)
		require.True(t, replayed, key)
		require.True(t, again.Equal(at), key)
	}
	require.Equal(t, 1, f.temporal.signalCalls, "a replay signals nothing")

	// A different decision is refused, and the same key naming it is a reuse.
	_, _, err = f.svc.DecideAsEndUser(a, approvalID, false, "", "")
	requireReason(t, err, connect.CodeFailedPrecondition, ReasonApprovalNotPending)
	_, _, err = f.svc.DecideAsEndUser(a, approvalID, true, "another comment", "")
	requireReason(t, err, connect.CodeFailedPrecondition, ReasonApprovalNotPending)
	_, _, err = f.svc.DecideAsEndUser(a, approvalID, false, "", "key-1")
	requireReason(t, err, connect.CodeAlreadyExists, ReasonIdempotencyKeyReused)
	require.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED, f.status(t, approvalID))
	require.Equal(t, 1, f.temporal.signalCalls)
}

// A denial's comment is what the run's agent is told, and an approval decided
// otherwise (here, by its run timing out) is no end user's to replay.
func TestEndUserDenialAndAnApprovalDecidedOtherwise(t *testing.T) {
	f := newEngineFixture(t)
	approvalID, _ := f.run(t, svcA, acme, f.euA, decider(""))
	a := f.endUser(t, f.acmeKey, acme, f.euA)

	_, _, err := f.svc.DecideAsEndUser(a, approvalID, false, "wrong customer", "")
	require.NoError(t, err)
	require.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED, f.status(t, approvalID))
	require.Equal(t, "wrong customer", f.temporal.signalArg.(map[string]interface{})["denial_reason"])

	expired, _ := f.run(t, svcA, acme, f.euA, decider(""))
	_, err = store.ResolvePendingApproval(context.Background(), f.repo.ORM(), expired,
		reliantv1.ApprovalStatus_APPROVAL_STATUS_EXPIRED, "no answer", "timeout", time.Now())
	require.NoError(t, err)
	_, _, err = f.svc.DecideAsEndUser(a, expired, true, "", "")
	requireReason(t, err, connect.CodeFailedPrecondition, ReasonApprovalNotPending)
}

// A run whose root declares `approval.decider: org_member` is decided by a
// member of its org in the app, never by its end user; and a run whose
// decider cannot be read (no recorded source) fails closed.
func TestEndUserRefusedWhereTheDeciderIsNotTheirs(t *testing.T) {
	f := newEngineFixture(t)
	a := f.endUser(t, f.acmeKey, acme, f.euA)

	member, _ := f.run(t, svcA, acme, f.euA, decider("org_member"))
	_, _, err := f.svc.DecideAsEndUser(a, member, true, "", "")
	requireReason(t, err, connect.CodeFailedPrecondition, ReasonOrgMemberDeciderRequired)

	unknown, _ := f.run(t, svcA, acme, f.euA, nil)
	_, _, err = f.svc.DecideAsEndUser(a, unknown, true, "", "")
	requireReason(t, err, connect.CodeFailedPrecondition, ReasonApprovalDeciderUnknown)

	explicit, _ := f.run(t, svcA, acme, f.euA, decider("end_user"))
	_, _, err = f.svc.DecideAsEndUser(a, explicit, true, "", "")
	require.NoError(t, err)

	require.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, f.status(t, member))
	require.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, f.status(t, unknown))
}

// `approval.decider: org_member` admits a live member of the run's org,
// signed in to the app, for that run only. A member of another org, a
// removed member, and every run that did not opt in keep today's owner-only
// rule (NotFound).
func TestOrgMemberDecidesOnlyWhereTheRunOptsIn(t *testing.T) {
	f := newEngineFixture(t)
	approve := func(ctx context.Context, id string) error {
		_, err := f.svc.Approve(ctx, connect.NewRequest(&reliantv1.ApproveRequest{RequestId: id}))
		return err
	}

	optedIn, _ := f.run(t, svcA, acme, f.euA, decider("org_member"))
	requireReason(t, approve(person("outsider"), optedIn), connect.CodeNotFound, "")
	requireReason(t, approve(person("removed"), optedIn), connect.CodeNotFound, "")
	require.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, f.status(t, optedIn))

	for name, d := range map[string]*string{"default": decider(""), "end_user": decider("end_user"), "no source": nil} {
		id, _ := f.run(t, svcA, acme, f.euA, d)
		requireReason(t, approve(person("member-1"), id), connect.CodeNotFound, "")
		require.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, f.status(t, id), name)
	}

	require.NoError(t, approve(person("member-1"), optedIn))
	require.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED, f.status(t, optedIn))
	require.Equal(t, "signal.approval."+optedIn, f.temporal.signalName)
}

// An owner-only card (a GTM email's) is decided by its chat's owner alone:
// not by a member of an org_member run, nor by the run's end user.
func TestOwnerOnlyCardIsItsOwnersAlone(t *testing.T) {
	f := newEngineFixture(t)
	ownerOnly := func(id string) {
		t.Helper()
		_, err := f.repo.ORM().Exec(context.Background(), `UPDATE approvals SET metadata = '{"owner_only":true}' WHERE id = $1`, id)
		require.NoError(t, err)
	}
	approve := func(user, id string) error {
		_, err := f.svc.Approve(person(user), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: id}))
		return err
	}

	members, _ := f.run(t, svcA, acme, "", decider("org_member"))
	ownerOnly(members)
	requireReason(t, approve("member-1", members), connect.CodeNotFound, "")
	require.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, f.status(t, members))

	endUsers, _ := f.run(t, svcA, acme, f.euA, decider("end_user"))
	ownerOnly(endUsers)
	_, _, err := f.svc.DecideAsEndUser(f.endUser(t, f.acmeKey, acme, f.euA), endUsers, true, "", "")
	requireReason(t, err, connect.CodeFailedPrecondition, ReasonDecidedInApp)
	require.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, f.status(t, endUsers))

	owned, _ := f.run(t, "member-1", acme, "", decider("org_member"))
	ownerOnly(owned)
	require.NoError(t, approve("member-1", owned))
	require.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED, f.status(t, owned))
}
