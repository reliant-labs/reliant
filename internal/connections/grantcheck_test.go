// Copyright (c) 2025 Reliant Labs

package connections_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	ormstore "github.com/reliant-labs/reliant/internal/store"
)

// The grant check of a grants-mode connection, against a real database: it is
// used only by a principal an administrator granted it to, judged from the
// run's own record, and refused before its secret is read.

const testDigest = "wfc1:" + "aaaaaaaa1111111111111111111111111111111111111111111111111111111"

// recordSource records, on the run's row, where its root workflow came from,
// as a run's first status does.
func (e *env) recordSource(runID, ref, source, path, digest string) {
	e.t.Helper()
	_, err := e.repo.RecordRunWorkflowSource(context.Background(), runID, db.RunWorkflowSource{
		Kind: db.RunSourceNone,
		Root: db.RunRootDefinition{Ref: ref, Source: source, Path: path, ClosureDigest: digest},
	})
	require.NoError(e.t, err)
}

func (e *env) grants() ormstore.ConnectionGrantExtStore {
	return ormstore.NewConnectionGrantExtStore(e.repo.ORM())
}

func (e *env) grantTo(conn *core.Connection, p core.GrantPrincipal) *core.ConnectionGrant {
	e.t.Helper()
	g := &core.ConnectionGrant{ConnectionID: conn.ID, Principal: p, GrantedBy: "admin"}
	require.NoError(e.t, e.grants().CreateGrant(context.Background(), g))
	return g
}

func (e *env) grantAttendedAgents(conn *core.Connection) *core.ConnectionGrant {
	return e.grantTo(conn, core.GrantPrincipal{Kind: core.GrantPrincipalAttendedAgent})
}

// accountWorkflow stores a complete account workflow of user and returns its
// draft id.
func (e *env) accountWorkflow(user, slug string) string {
	e.t.Helper()
	now := time.Now().UTC()
	id := uuid.NewString()
	require.NoError(e.t, e.repo.CreateWorkflowDraft(context.Background(), &db.WorkflowDraft{
		ID: id, UserID: user, Name: slug, Slug: slug, Definition: "name: " + slug + "\n",
		Status: db.WorkflowDraftStatusComplete, CreatedAt: now, UpdatedAt: now, Version: 1,
	}))
	return id
}

// accountRun is a run of user whose root is the account workflow slug at digest.
func (e *env) accountRun(user, slug, digest string) string {
	run := e.newRun(user)
	e.recordSource(run, slug, "user", "", digest)
	return run
}

func (e *env) projectRun(user, ref, path, digest string) string {
	run := e.newRun(user)
	e.recordSource(run, ref, "project", path, digest)
	return run
}

func accountPrincipal(draftID, digest string) core.GrantPrincipal {
	return core.GrantPrincipal{Kind: core.GrantPrincipalWorkflow, Source: core.WorkflowSourceAccount, WorkflowID: draftID, Digest: digest}
}

const projectPath = ".reliant/workflows/sync.yaml"

func projectPrincipal(digest string) core.GrantPrincipal {
	return core.GrantPrincipal{Kind: core.GrantPrincipalWorkflow, Source: core.WorkflowSourceProject, ProjectID: "test-project", Path: projectPath, Digest: digest}
}

// recordingFiler records every filing; fail makes it return an error.
type recordingFiler struct {
	mu    sync.Mutex
	calls []filing
	fail  error
}

type filing struct {
	connectionID string
	principal    core.GrantPrincipal
	runID        string
	chatID       string
}

func (f *recordingFiler) File(_ context.Context, connectionID string, p core.GrantPrincipal, runID, chatID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, filing{connectionID, p, runID, chatID})
	return f.fail
}

func (f *recordingFiler) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// storeFiler files through the real request table, as the service P6 adds
// does: one pending row per (connection, principal, digest).
type storeFiler struct{ e *env }

func (f storeFiler) File(ctx context.Context, connectionID string, p core.GrantPrincipal, runID, _ string) error {
	_, _, err := ormstore.NewConnectionGrantRequestExtStore(f.e.repo.ORM()).UpsertGrantRequest(ctx, &core.ConnectionGrantRequest{
		ConnectionID: connectionID, Workflow: p, RequestedBy: "alice", RunID: runID,
	})
	return err
}

// withFiler is e's resolver with filer.
func (e *env) withFiler(st *auditedStore, filer connections.GrantRequestFiler) *connections.Resolver {
	return connections.NewResolver(connections.ResolverDeps{
		Owners: connections.NewOwners(e.repo.ORM()), Runs: ormstore.NewWorkflowExtStore(e.repo.ORM()),
		Grants: e.grants(), Drafts: ormstore.NewWorkflowDraftExtStore(e.repo.ORM()), Attendance: attendedByPerson{}, Filer: filer,
		Store: st, Tokens: connections.NewTokenSource(st, e.vault, e.providers, nil),
	})
}

func site(run string, automation, person bool) connections.CallSite {
	return connections.CallSite{RunID: run, NodeID: "n1", ToolCallID: "tc1", Placement: connections.PlacementServer, Automation: automation, ActingPerson: person}
}

func notGranted(t *testing.T, err error, msg string) {
	t.Helper()
	require.Error(t, err, msg)
	assert.Equal(t, connections.CodeFailedPrecondition, connections.CodeOf(err), msg)
	var ce *connections.Error
	require.ErrorAs(t, err, &ce, msg)
	assert.Equal(t, core.ConnectionReasonNotGranted, ce.Reason, msg)
}

func grantReason(t *testing.T, err error) string {
	t.Helper()
	var ce *connections.Error
	require.ErrorAs(t, err, &ce)
	return ce.Reason
}

func (e *env) kindCount(connID, kind string) int {
	return e.count(`SELECT count(*) FROM connection_events WHERE connection_id = $1 AND kind = $2`, connID, kind)
}

func TestGrantCheck_AccountWorkflowIsGrantedByDraftIdAndDigest(t *testing.T) {
	e, st := newAuditEnv(t)
	filer := &recordingFiler{}
	r := e.withFiler(st, filer)
	conn := e.apiKeyConnectionFor("", "alice", "", core.ConnectionAccessGrants, "key-canary-g1")
	id := e.accountWorkflow("alice", "crm-sync")
	g := e.grantTo(conn, accountPrincipal(id, testDigest))
	ctx := context.Background()
	ref := connections.Ref{ConnectionID: conn.ID}

	run := e.accountRun("alice", "crm-sync", testDigest)
	res, err := r.ForCall(ctx, site(run, true, true), ref)
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, 0, filer.count())

	used := e.eventsOf(conn.ID)
	var row core.ConnectionEvent
	for _, ev := range used {
		if ev.Kind == core.ConnectionEventUsed {
			row = ev
		}
	}
	require.Equal(t, core.ConnectionEventUsed, row.Kind)
	assert.Equal(t, g.ID, row.GrantID, "the use carries the grant that allowed it")
	require.NotNil(t, row.Principal)
	assert.Equal(t, accountPrincipal(id, testDigest), *row.Principal)
	assert.Equal(t, run, row.RunID)

	// The same workflow at another digest is a different principal.
	run2 := e.accountRun("alice", "crm-sync", "wfc1:"+strings.Repeat("b", 64))
	_, err = r.ForCall(ctx, site(run2, true, true), ref)
	notGranted(t, err, "digest mismatch")
}

func TestGrantCheck_ProjectWorkflowByProjectAndPath(t *testing.T) {
	e, st := newAuditEnv(t)
	r := e.withFiler(st, &recordingFiler{})
	conn := e.apiKeyConnectionFor("", "alice", "", core.ConnectionAccessGrants, "key-canary-g2")
	e.grantTo(conn, projectPrincipal(testDigest))
	ref := connections.Ref{ConnectionID: conn.ID}
	ctx := context.Background()

	_, err := r.ForCall(ctx, site(e.projectRun("alice", "sync", projectPath, testDigest), true, true), ref)
	require.NoError(t, err)

	_, err = r.ForCall(ctx, site(e.projectRun("alice", "sync", ".reliant/workflows/other.yaml", testDigest), true, true), ref)
	notGranted(t, err, "another path")
	_, err = r.ForCall(ctx, site(e.projectRun("alice", "sync", projectPath, "wfc1:"+strings.Repeat("c", 64)), true, true), ref)
	notGranted(t, err, "another digest")
}

// A project file named like a granted account workflow is not that workflow,
// and neither is the reverse: the source kind and the id or path are part of
// the principal.
func TestGrantCheck_ShadowingNeverInheritsAGrant(t *testing.T) {
	e, st := newAuditEnv(t)
	r := e.withFiler(st, &recordingFiler{})
	ctx := context.Background()
	acct := e.apiKeyConnectionFor("", "alice", "", core.ConnectionAccessGrants, "key-canary-g3")
	id := e.accountWorkflow("alice", "gtm-crm-sync")
	e.grantTo(acct, accountPrincipal(id, testDigest))

	// Same slug, same digest, but the root resolved to a project file.
	_, err := r.ForCall(ctx, site(e.projectRun("alice", "gtm-crm-sync", ".reliant/workflows/gtm-crm-sync.yaml", testDigest), true, true), connections.Ref{ConnectionID: acct.ID})
	notGranted(t, err, "a project file named like the granted account workflow")

	proj := e.apiKeyConnectionFor("", "alice", "", core.ConnectionAccessGrants, "key-canary-g4")
	e.grantTo(proj, projectPrincipal(testDigest))
	e.accountWorkflow("alice", "sync")
	_, err = r.ForCall(ctx, site(e.accountRun("alice", "sync", testDigest), true, true), connections.Ref{ConnectionID: proj.ID})
	notGranted(t, err, "an account workflow named like the granted project file")

	// An account run whose slug is no longer any draft (deleted) matches nothing.
	_, err = r.ForCall(ctx, site(e.accountRun("alice", "deleted-one", testDigest), true, true), connections.Ref{ConnectionID: acct.ID})
	notGranted(t, err, "an account root that names no workflow")

	// Another person's workflow of the same slug is another draft id.
	e.accountWorkflow("bob", "gtm-crm-sync")
	_, err = r.ForCall(ctx, site(e.accountRun("bob", "gtm-crm-sync", testDigest), true, true), connections.Ref{ConnectionID: acct.ID})
	require.Error(t, err)
}

func TestGrantCheck_RevokedAndSupersededGrantsAreRefused(t *testing.T) {
	e, st := newAuditEnv(t)
	r := e.withFiler(st, &recordingFiler{})
	ctx := context.Background()
	conn := e.apiKeyConnectionFor("", "alice", "", core.ConnectionAccessGrants, "key-canary-g5")
	id := e.accountWorkflow("alice", "crm-sync")
	ref := connections.Ref{ConnectionID: conn.ID}
	old := e.grantTo(conn, accountPrincipal(id, testDigest))

	_, err := r.ForCall(ctx, site(e.accountRun("alice", "crm-sync", testDigest), true, true), ref)
	require.NoError(t, err)

	newDigest := "wfc1:" + strings.Repeat("d", 64)
	_, err = e.grants().SupersedeGrant(ctx, &core.ConnectionGrant{ConnectionID: conn.ID, Principal: accountPrincipal(id, newDigest), GrantedBy: "admin"})
	require.NoError(t, err)
	_, err = r.ForCall(ctx, site(e.accountRun("alice", "crm-sync", testDigest), true, true), ref)
	notGranted(t, err, "the superseded version")
	_, err = r.ForCall(ctx, site(e.accountRun("alice", "crm-sync", newDigest), true, true), ref)
	require.NoError(t, err, "the new version")

	live, err := e.grants().ListGrants(ctx, conn.ID, false)
	require.NoError(t, err)
	require.Len(t, live, 1)
	_, err = e.grants().RevokeGrant(ctx, conn.ID, live[0].ID, "admin")
	require.NoError(t, err)
	_, err = r.ForCall(ctx, site(e.accountRun("alice", "crm-sync", newDigest), true, true), ref)
	notGranted(t, err, "revoked")
	_ = old
}

func TestGrantCheck_AttendedAgentNeedsAPersonsAttendedChat(t *testing.T) {
	e, st := newAuditEnv(t)
	filer := &recordingFiler{}
	r := e.withFiler(st, filer)
	ctx := context.Background()
	conn := e.apiKeyConnectionFor("", "alice", "", core.ConnectionAccessGrants, "key-canary-g6")
	ref := connections.Ref{ConnectionID: conn.ID}
	e.grantAttendedAgents(conn)
	run := e.newRun("alice") // a plain chat: a built-in root

	_, err := r.ForCall(ctx, site(run, false, true), ref)
	require.NoError(t, err, "a person's attended chat")
	_, err = r.ForCall(ctx, site(run, true, true), ref)
	notGranted(t, err, "an unattended run of a built-in workflow")
	_, err = r.ForCall(ctx, site(run, false, false), ref)
	notGranted(t, err, "the call speaks as no person")

	// A non-builtin root never matches the attended agent, attended or not.
	_, err = r.ForCall(ctx, site(e.accountRun("alice", "crm-sync", testDigest), false, true), ref)
	notGranted(t, err, "an account workflow in an attended chat")
	_, err = r.ForCall(ctx, site(e.projectRun("alice", "sync", projectPath, testDigest), false, true), ref)
	notGranted(t, err, "a project workflow in an attended chat")
	require.Equal(t, 1, filer.count(), "only the project workflow's refusal asks for a grant")
	assert.Equal(t, core.GrantPrincipalWorkflow, filer.calls[0].principal.Kind, "a request is for a workflow, never for the attended agent")
}

func TestGrantCheck_AttendedAgentNeedsAnAdminsGrantToo(t *testing.T) {
	e, st := newAuditEnv(t)
	filer := &recordingFiler{}
	r := e.withFiler(st, filer)
	conn := e.apiKeyConnectionFor("", "alice", "", core.ConnectionAccessGrants, "key-canary-g7")
	_, err := r.ForCall(context.Background(), site(e.newRun("alice"), false, true), connections.Ref{ConnectionID: conn.ID})
	notGranted(t, err, "no grant")
	assert.Contains(t, err.Error(), "members' agent chats may not use it")
	assert.Equal(t, 0, filer.count())
	assert.Equal(t, 1, e.kindCount(conn.ID, core.ConnectionEventDenied))
}

func TestGrantCheck_OrgConnectionMembership(t *testing.T) {
	e, st := newAuditEnv(t)
	r := e.withFiler(st, &recordingFiler{})
	conn := e.apiKeyConnectionFor("", "admin", "org-1", core.ConnectionAccessGrants, "key-canary-g8")
	e.grantAttendedAgents(conn)
	ref := connections.Ref{ConnectionID: conn.ID}

	members := orgMembers{"org-1": {"dana"}, "org-2": {"erin"}}
	ctx := authz.WithMembership(context.Background(), members)
	_, err := r.ForCall(ctx, site(e.newRunInOrg("dana", "org-1"), false, true), ref)
	require.NoError(t, err, "a live member")

	_, err = r.ForCall(ctx, site(e.newRunInOrg("frank", "org-1"), false, true), ref)
	require.Error(t, err, "not a member")
	_, err = r.ForCall(ctx, site(e.newRunInOrg("erin", "org-2"), false, true), ref)
	require.Error(t, err, "a member of another org")

	outage := authz.WithMembership(context.Background(), membershipOutage{})
	_, err = r.ForCall(outage, site(e.newRunInOrg("dana", "org-1"), false, true), ref)
	require.Error(t, err)
	assert.Equal(t, connections.CodeUnavailable, connections.CodeOf(err), "an outage never allows")
}

func TestGrantCheck_NoRunSourceOrDynamicRefRefusesWithoutARequest(t *testing.T) {
	e, st := newAuditEnv(t)
	filer := &recordingFiler{}
	r := e.withFiler(st, filer)
	ctx := context.Background()
	conn := e.apiKeyConnectionFor("", "alice", "", core.ConnectionAccessGrants, "key-canary-g9")
	id := e.accountWorkflow("alice", "crm-sync")
	e.grantTo(conn, accountPrincipal(id, testDigest))
	e.grantAttendedAgents(conn)
	ref := connections.Ref{ConnectionID: conn.ID}

	// A run that recorded no source: not even a built-in root is assumed.
	bare := e.newRun("alice")
	_, err := e.raw.Exec(`UPDATE workflows SET workflow_source_json = NULL WHERE id = $1`, bare)
	require.NoError(t, err)
	_, err = r.ForCall(ctx, site(bare, false, true), ref)
	require.Error(t, err)
	assert.Equal(t, core.ConnectionReasonNoRunSource, grantReason(t, err))

	// A run whose source cannot be read.
	garbled := e.newRun("alice")
	_, err = e.raw.Exec(`UPDATE workflows SET workflow_source_json = '{not json' WHERE id = $1`, garbled)
	require.NoError(t, err)
	_, err = r.ForCall(ctx, site(garbled, false, true), ref)
	assert.Equal(t, core.ConnectionReasonNoRunSource, grantReason(t, err))

	// A workflow that runs a sub-workflow chosen at run time has no digest,
	// and says why; one whose record has no reason is only "no digest".
	dyn := e.newRun("alice")
	_, err = e.repo.RecordRunWorkflowSource(ctx, dyn, db.RunWorkflowSource{Kind: db.RunSourceNone,
		Root: db.RunRootDefinition{Ref: "crm-sync", Source: "user", ClosureReason: "dynamic_ref"}})
	require.NoError(t, err)
	_, err = r.ForCall(ctx, site(dyn, true, true), ref)
	assert.Equal(t, core.ConnectionReasonDynamicRef, grantReason(t, err))
	dynProject := e.newRun("alice")
	_, err = e.repo.RecordRunWorkflowSource(ctx, dynProject, db.RunWorkflowSource{Kind: db.RunSourceNone,
		Root: db.RunRootDefinition{Ref: "sync", Source: "project", Path: projectPath, ClosureReason: "dynamic_ref"}})
	require.NoError(t, err)
	_, err = r.ForCall(ctx, site(dynProject, true, true), ref)
	assert.Equal(t, core.ConnectionReasonDynamicRef, grantReason(t, err))
	bare = e.accountRun("alice", "crm-sync", "")
	_, err = r.ForCall(ctx, site(bare, true, true), ref)
	assert.Equal(t, core.ConnectionReasonNoDigest, grantReason(t, err))

	assert.Equal(t, 0, filer.count(), "neither files a request")
	assert.Equal(t, 5, e.kindCount(conn.ID, core.ConnectionEventDenied), "each is a denied use")
	assert.Equal(t, 0, e.kindCount(conn.ID, core.ConnectionEventUsed))
}

// A run's own tree: a sub-workflow or spawned agent carries the root's record.
func TestGrantCheck_ASubRunUsesItsRootsPrincipal(t *testing.T) {
	e, st := newAuditEnv(t)
	r := e.withFiler(st, &recordingFiler{})
	conn := e.apiKeyConnectionFor("", "alice", "", core.ConnectionAccessGrants, "key-canary-g10")
	id := e.accountWorkflow("alice", "crm-sync")
	e.grantTo(conn, accountPrincipal(id, testDigest))
	root := e.accountRun("alice", "crm-sync", testDigest)

	child := e.newRun("alice")
	parent := root
	_, err := e.raw.Exec(`UPDATE workflows SET parent_id = $1, workflow_name = 'builtin://agent' WHERE id = $2`, parent, child)
	require.NoError(t, err)
	_, err = e.raw.Exec(`UPDATE workflows SET workflow_source_json = NULL WHERE id = $1`, child)
	require.NoError(t, err)
	_, err = r.ForCall(context.Background(), site(child, true, true), connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err, "a child of a granted root")

	// A child whose own record claims to be built-in is still its root's: the
	// root's workflow grant allows it, and the attended agent's would not.
	e.recordSource(child, "builtin://agent", "builtin", "", "")
	_, err = r.ForCall(context.Background(), site(child, false, true), connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err)
	var used core.ConnectionEvent
	for _, ev := range e.eventsOf(conn.ID) {
		if ev.Kind == core.ConnectionEventUsed {
			used = ev
		}
	}
	require.NotNil(t, used.Principal)
	assert.Equal(t, core.GrantPrincipalWorkflow, used.Principal.Kind)
}

func TestGrantCheck_RefusalDeniesFilesAndNeverReadsTheToken(t *testing.T) {
	e, st := newAuditEnv(t)
	filer := &recordingFiler{}
	r := e.withFiler(st, filer)
	conn := e.apiKeyConnectionFor("", "alice", "", core.ConnectionAccessGrants, "key-canary-g11")
	id := e.accountWorkflow("alice", "crm-sync")
	run := e.accountRun("alice", "crm-sync", testDigest)
	st.secretReads.Store(0)

	_, err := r.ForCall(context.Background(), site(run, true, true), connections.Ref{ConnectionID: conn.ID})
	notGranted(t, err, "no grant")
	assert.EqualValues(t, 0, st.secretReads.Load(), "the token is never read for a refused use")
	assert.NotContains(t, err.Error(), "key-canary-g11")
	assert.Contains(t, err.Error(), `connection "`+conn.Name+`" is not granted to workflow crm-sync (version wfc1:aaaaaaaa…).`)
	assert.Contains(t, err.Error(), "The connection's owner was asked to approve it: Settings → Integrations → "+conn.Name+" → Requests.")
	assert.Equal(t, 0, e.kindCount(conn.ID, core.ConnectionEventUsed))

	require.Equal(t, 1, filer.count())
	call := filer.calls[0]
	assert.Equal(t, conn.ID, call.connectionID)
	assert.Equal(t, accountPrincipal(id, testDigest), call.principal, "the run's recorded digest, as MatchGrant compared it")
	assert.Equal(t, run, call.runID)
	assert.NotEmpty(t, call.chatID)

	var denied core.ConnectionEvent
	for _, ev := range e.eventsOf(conn.ID) {
		if ev.Kind == core.ConnectionEventDenied {
			denied = ev
		}
	}
	require.Equal(t, core.ConnectionEventDenied, denied.Kind)
	assert.Equal(t, core.ConnectionReasonNotGranted, denied.Reason)
	assert.Equal(t, core.ConnectionOutcomeDenied, denied.Outcome)
	assert.Equal(t, run, denied.RunID)
	require.NotNil(t, denied.Principal)
	assert.Equal(t, accountPrincipal(id, testDigest), *denied.Principal)
}

func TestGrantCheck_RequestIsIdempotentAcrossCronTicks(t *testing.T) {
	e, st := newAuditEnv(t)
	r := e.withFiler(st, storeFiler{e})
	conn := e.apiKeyConnectionFor("", "alice", "", core.ConnectionAccessGrants, "key-canary-g12")
	e.accountWorkflow("alice", "crm-sync")

	for i := 0; i < 3; i++ {
		_, err := r.ForCall(context.Background(), site(e.accountRun("alice", "crm-sync", testDigest), true, true), connections.Ref{ConnectionID: conn.ID})
		notGranted(t, err, "tick")
	}
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM connection_grant_requests WHERE connection_id = $1 AND status = 'pending'`, conn.ID))
	assert.Equal(t, 3, e.kindCount(conn.ID, core.ConnectionEventDenied), "every refused use is its own audit row")

	// The workflow changed: a new version asks again.
	_, err := r.ForCall(context.Background(), site(e.accountRun("alice", "crm-sync", "wfc1:"+strings.Repeat("e", 64)), true, true), connections.Ref{ConnectionID: conn.ID})
	notGranted(t, err, "new version")
	assert.Equal(t, 2, e.count(`SELECT count(*) FROM connection_grant_requests WHERE connection_id = $1 AND status = 'pending'`, conn.ID))
}

func TestGrantCheck_NilOrFailingFilerStillRefuses(t *testing.T) {
	e, st := newAuditEnv(t)
	conn := e.apiKeyConnectionFor("", "alice", "", core.ConnectionAccessGrants, "key-canary-g13")
	e.accountWorkflow("alice", "crm-sync")
	ref := connections.Ref{ConnectionID: conn.ID}

	_, err := e.withFiler(st, nil).ForCall(context.Background(), site(e.accountRun("alice", "crm-sync", testDigest), true, true), ref)
	notGranted(t, err, "nil filer")
	assert.Contains(t, err.Error(), "Ask the connection's owner to approve it", "no request stands, so it does not say one was filed")

	failing := &recordingFiler{fail: errors.New("requests are down")}
	_, err = e.withFiler(st, failing).ForCall(context.Background(), site(e.accountRun("alice", "crm-sync", testDigest), true, true), ref)
	notGranted(t, err, "failing filer")
	assert.Equal(t, 1, failing.count())
	assert.NotContains(t, err.Error(), "was asked")
}

func TestGrantCheck_NoGrantStoreMeansNothingIsGranted(t *testing.T) {
	e, st := newAuditEnv(t)
	conn := e.apiKeyConnectionFor("", "alice", "", core.ConnectionAccessGrants, "key-canary-g14")
	r := connections.NewResolver(connections.ResolverDeps{
		Owners: connections.NewOwners(e.repo.ORM()), Runs: ormstore.NewWorkflowExtStore(e.repo.ORM()),
		Store: st, Tokens: connections.NewTokenSource(st, e.vault, e.providers, nil),
	})
	_, err := r.ForCall(context.Background(), site(e.newRun("alice"), false, true), connections.Ref{ConnectionID: conn.ID})
	notGranted(t, err, "no matcher")
}

func TestGrantCheck_ForUserAndUsableByRefuseGrantsMode(t *testing.T) {
	e, st := newAuditEnv(t)
	r := e.withFiler(st, &recordingFiler{})
	conn := e.apiKeyConnectionFor("", "alice", "", core.ConnectionAccessGrants, "key-canary-g15")
	e.grantAttendedAgents(conn)
	ref := connections.Ref{ConnectionID: conn.ID}
	ctx := context.Background()

	_, err := r.ForUser(ctx, "alice", ref)
	notGranted(t, err, "ForUser")
	err = r.UsableBy(ctx, "alice", "", ref)
	notGranted(t, err, "UsableBy")

	res := r.UsableByDetail(ctx, "alice", "", ref)
	notGranted(t, res.Err, "UsableByDetail")
	assert.Equal(t, core.ConnectionAccessGrants, res.AccessMode)
	assert.Equal(t, []string{"api.example.com"}, res.AllowedHosts)
	assert.Equal(t, conn.ID, res.ConnectionID)
	assert.Equal(t, 1, e.kindCount(conn.ID, core.ConnectionEventDenied), "only ForUser, a use, left a row; the read-only checks wrote none")
}

// Usable answers exactly what ForCall would for the same call, with no row and
// no request of its own.
func TestGrantCheck_UsableMirrorsForCall(t *testing.T) {
	e, st := newAuditEnv(t)
	filer := &recordingFiler{}
	r := e.withFiler(st, filer)
	ctx := context.Background()
	conn := e.apiKeyConnectionFor("", "alice", "", core.ConnectionAccessGrants, "key-canary-g16")
	id := e.accountWorkflow("alice", "crm-sync")
	e.grantTo(conn, accountPrincipal(id, testDigest))
	e.grantAttendedAgents(conn)
	ref := connections.Ref{ConnectionID: conn.ID}

	calls := map[string]connections.CallSite{
		"granted account":         site(e.accountRun("alice", "crm-sync", testDigest), true, true),
		"stale account":           site(e.accountRun("alice", "crm-sync", "wfc1:"+strings.Repeat("f", 64)), true, true),
		"dynamic":                 site(e.accountRun("alice", "crm-sync", ""), true, true),
		"attended chat":           site(e.newRun("alice"), false, true),
		"automated builtin":       site(e.newRun("alice"), true, true),
		"project not granted":     site(e.projectRun("alice", "sync", projectPath, testDigest), true, true),
		"attended account (deny)": site(e.accountRun("alice", "crm-sync", testDigest), false, true),
	}
	usables := map[string]map[connections.Ref]error{}
	details := map[string]map[connections.Ref]connections.UsableResult{}
	for name, call := range calls {
		u, err := r.Usable(ctx, call, []connections.Ref{ref})
		require.NoError(t, err, name)
		d, err := r.UsableDetail(ctx, call, []connections.Ref{ref})
		require.NoError(t, err, name)
		usables[name], details[name] = u, d
	}
	assert.Equal(t, 0, e.kindCount(conn.ID, core.ConnectionEventDenied), "Usable writes no denied row")
	assert.Equal(t, 0, filer.count(), "Usable files no request")

	for name, call := range calls {
		_, forCallErr := r.ForCall(ctx, call, ref)
		assert.Equal(t, forCallErr == nil, usables[name][ref] == nil, name)
		assert.Equal(t, connections.CodeOf(forCallErr), connections.CodeOf(usables[name][ref]), name)
		if forCallErr != nil {
			assert.Equal(t, grantReason(t, forCallErr), grantReason(t, usables[name][ref]), name)
		}
		assert.Equal(t, []string{"api.example.com"}, details[name][ref].AllowedHosts, name)
		assert.Equal(t, core.ConnectionAccessGrants, details[name][ref].AccessMode, name)
	}
}

// httpManifest is the generic HTTP integration, as the catalog declares it:
// any public host, hosts required, a connection optional.
const httpManifest = `
id: http
version: 1
display_name: HTTP
connection:
  allow_any_public_host: true
  requires_allowed_hosts: true
  auth_optional: true
  auth:
    - api_key: {}
    - basic: {}
actions:
  - id: request
    placement: server
    params: { type: object, properties: { url: { type: string } } }
    request: { method: GET, url: "{{ params.url }}" }
`

func TestGrantCheck_GrantedConnectionsForListsOnlyWhatTheRunMayUse(t *testing.T) {
	e, st := newAuditEnv(t)
	providers, err := connections.ProvidersFromCatalog(testManifests(t, httpManifest), connections.OAuthClientsFromEnv(oauthEnv(nil)))
	require.NoError(t, err)
	e.providers = providers
	filer := &recordingFiler{}
	r := e.withFiler(st, filer)
	ctx := context.Background()
	granted := e.apiKeyConnectionFor("http", "alice", "", core.ConnectionAccessGrants, "key-canary-g17")
	e.apiKeyConnectionFor("http", "alice", "", core.ConnectionAccessGrants, "key-canary-g18") // not granted
	e.grantAttendedAgents(granted)
	e.apiKeyConnectionFor("http", "alice", "", core.ConnectionAccessOwner, "key-canary-g19") // owner mode: not discoverable here

	// A grants-mode row of another integration, granted to the attended agent
	// too, is not what an http call names: it is never listed. Inserted
	// directly, as no create path makes one.
	other := e.apiKeyConnectionFor("svc", "alice", "", core.ConnectionAccessGrants, "key-canary-g27")
	e.grantAttendedAgents(other)
	gh := e.apiKeyConnectionFor("github", "alice", "", core.ConnectionAccessGrants, "key-canary-g28")
	e.grantAttendedAgents(gh)

	got, err := r.GrantedConnectionsFor(ctx, site(e.newRun("alice"), false, true))
	require.NoError(t, err)
	require.Len(t, got, 1, "only the http connection: %+v", got)
	assert.Equal(t, connections.GrantedConnection{ID: granted.ID, Name: granted.Name, AllowedHosts: []string{"api.example.com"}}, got[0])

	// What is listed is what an http call resolves, and what is not is not.
	run := e.newRun("alice")
	for id, ok := range map[string]bool{granted.ID: true, other.ID: false, gh.ID: false} {
		_, err := r.ForCall(ctx, site(run, false, true), connections.Ref{ConnectionID: id, IntegrationID: "http"})
		assert.Equal(t, ok, err == nil, id)
	}

	got, err = r.GrantedConnectionsFor(ctx, site(e.newRun("alice"), true, true))
	require.NoError(t, err)
	assert.Empty(t, got, "an unattended run is not an attended agent")
	assert.Equal(t, 0, filer.count())

	_, err = r.GrantedConnectionsFor(ctx, connections.CallSite{RunID: e.newRun("alice"), Placement: connections.PlacementDaemon})
	require.Error(t, err)
}

// Attendance of a builtin root is the server's rule (a trigger-launched chat
// stays unattended until a person-credential turn), and the filer adapter files
// one pending request per version.

func TestGrantCheck_NoRunRefusalsLeaveADeniedRowAttributedToTheAsker(t *testing.T) {
	e, st := newAuditEnv(t)
	r := e.withFiler(st, &recordingFiler{})
	conn := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-g20")
	_, err := r.ForUser(context.Background(), "alice", connections.Ref{ConnectionID: conn.ID})
	notGranted(t, err, "ForUser")
	var denied []core.ConnectionEvent
	for _, ev := range e.eventsOf(conn.ID) {
		if ev.Kind == core.ConnectionEventDenied {
			denied = append(denied, ev)
		}
	}
	require.Len(t, denied, 1)
	assert.Equal(t, "alice", denied[0].UserID)
	assert.Equal(t, "user:alice", denied[0].Actor)
	assert.Equal(t, core.ConnectionReasonNotGranted, denied[0].Reason)
	assert.Equal(t, 0, e.kindCount(conn.ID, core.ConnectionEventUsed))
}

// A run recorded with its project and draft id uses them, and the live lookup
// is only for records that predate them.
func TestGrantCheck_UsesTheRecordedProjectAndDraftId(t *testing.T) {
	e, st := newAuditEnv(t)
	r := e.withFiler(st, &recordingFiler{})
	ctx := context.Background()
	conn := e.apiKeyConnectionFor("", "alice", "", core.ConnectionAccessGrants, "key-canary-g21")
	id := e.accountWorkflow("alice", "crm-sync")
	e.grantTo(conn, accountPrincipal(id, testDigest))
	other := e.accountWorkflow("alice", "renamed-later")

	// Recorded draft id: the slug the ref names no longer decides.
	run := e.newRun("alice")
	_, err := e.repo.RecordRunWorkflowSource(ctx, run, db.RunWorkflowSource{Kind: db.RunSourceNone,
		Root: db.RunRootDefinition{Ref: "renamed-later", Source: "user", ClosureDigest: testDigest, DraftID: id}})
	require.NoError(t, err)
	_, err = r.ForCall(ctx, site(run, true, true), connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err, "the recorded id is the granted workflow's")

	// A recorded id of another workflow is refused whatever the slug says.
	run2 := e.newRun("alice")
	_, err = e.repo.RecordRunWorkflowSource(ctx, run2, db.RunWorkflowSource{Kind: db.RunSourceNone,
		Root: db.RunRootDefinition{Ref: "crm-sync", Source: "user", ClosureDigest: testDigest, DraftID: other}})
	require.NoError(t, err)
	_, err = r.ForCall(ctx, site(run2, true, true), connections.Ref{ConnectionID: conn.ID})
	notGranted(t, err, "another draft id")

	// A recorded project id binds the project file, not the run's chat.
	pc := e.apiKeyConnectionFor("", "alice", "", core.ConnectionAccessGrants, "key-canary-g22")
	e.grantTo(pc, core.GrantPrincipal{Kind: core.GrantPrincipalWorkflow, Source: core.WorkflowSourceProject, ProjectID: "recorded-project", Path: projectPath, Digest: testDigest})
	run3 := e.newRun("alice")
	_, err = e.repo.RecordRunWorkflowSource(ctx, run3, db.RunWorkflowSource{Kind: db.RunSourceNone,
		Root: db.RunRootDefinition{Ref: "sync", Source: "project", Path: projectPath, ClosureDigest: testDigest, ProjectID: "recorded-project"}})
	require.NoError(t, err)
	_, err = r.ForCall(ctx, site(run3, true, true), connections.Ref{ConnectionID: pc.ID})
	require.NoError(t, err)
}

// A digest missing for a reason other than a run-time sub-workflow is not
// reported as one.
func TestGrantCheck_NoDigestReasonIsNotMislabelledDynamicRef(t *testing.T) {
	e, st := newAuditEnv(t)
	filer := &recordingFiler{}
	r := e.withFiler(st, filer)
	ctx := context.Background()
	conn := e.apiKeyConnectionFor("", "alice", "", core.ConnectionAccessGrants, "key-canary-g23")
	for reason, want := range map[string]string{
		"dynamic_ref":        core.ConnectionReasonDynamicRef,
		"unresolvable_ref":   core.ConnectionReasonNoDigest,
		"source_unavailable": core.ConnectionReasonNoDigest,
		"":                   core.ConnectionReasonNoDigest,
		"<script>":           core.ConnectionReasonNoDigest,
	} {
		run := e.newRun("alice")
		_, err := e.repo.RecordRunWorkflowSource(ctx, run, db.RunWorkflowSource{Kind: db.RunSourceNone,
			Root: db.RunRootDefinition{Ref: "crm-sync", Source: "user", ClosureReason: reason}})
		require.NoError(t, err)
		_, err = r.ForCall(ctx, site(run, true, true), connections.Ref{ConnectionID: conn.ID})
		require.Error(t, err, reason)
		assert.Equal(t, want, grantReason(t, err), reason)
		assert.NotContains(t, err.Error(), "<script>")
	}
	assert.Equal(t, 0, filer.count())
}

// A thread that names no workflow has no recorded source: it does not borrow
// the chat's root run.
func TestGrantCheck_AThreadWithNoWorkflowHasNoRunSource(t *testing.T) {
	e, st := newAuditEnv(t)
	r := e.withFiler(st, &recordingFiler{})
	conn := e.apiKeyConnectionFor("", "alice", "", core.ConnectionAccessGrants, "key-canary-g24")
	root := e.newRun("alice") // a chat whose root run records a builtin source

	now := time.Now().UTC()
	thread := uuid.NewString()
	_, err := e.repo.CreateThread(context.Background(), &db.Thread{ID: thread, ChatID: root, CreatedAt: now})
	require.NoError(t, err)
	_, err = r.ForCall(context.Background(), site(thread, false, true), connections.Ref{ConnectionID: conn.ID})
	require.Error(t, err)
	assert.Equal(t, core.ConnectionReasonNoRunSource, grantReason(t, err))
}

func TestGrantCheck_DisplayNameIsCutOnARuneBoundary(t *testing.T) {
	e, st := newAuditEnv(t)
	r := e.withFiler(st, &recordingFiler{})
	conn := e.apiKeyConnectionFor("", "alice", "", core.ConnectionAccessGrants, "key-canary-g25")
	name := strings.Repeat("é", 100)
	e.accountWorkflow("alice", "crm-sync")
	run := e.newRun("alice")
	e.recordSource(run, name, "user", "", testDigest)
	_, err := r.ForCall(context.Background(), site(run, true, true), connections.Ref{ConnectionID: conn.ID})
	require.Error(t, err)
	assert.True(t, utf8Valid(err.Error()), "a message is valid text however long the workflow's name")
	assert.Contains(t, err.Error(), strings.Repeat("é", 80)+"...")
}

func utf8Valid(s string) bool { return strings.ToValidUTF8(s, "") == s }

// The production filer files once per pending version, writes the requested
// event, and names the chat's owner as who asked.
func TestGrantRequestFiler_IsIdempotentAndWritesTheRequestedEvent(t *testing.T) {
	e, _ := newAuditEnv(t)
	conn := e.apiKeyConnectionFor("", "alice", "", core.ConnectionAccessGrants, "key-canary-g26")
	id := e.accountWorkflow("alice", "crm-sync")
	run := e.newRun("alice")
	filer := connections.NewGrantRequestFiler(ormstore.NewChatsWithActivityExtStore(e.repo.ORM()), ormstore.NewConnectionGrantRequestExtStore(e.repo.ORM()))
	ctx := context.Background()
	p := accountPrincipal(id, testDigest)

	for i := 0; i < 3; i++ {
		require.NoError(t, filer.File(ctx, conn.ID, p, run, run))
	}
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM connection_grant_requests WHERE connection_id = $1 AND status = 'pending' AND requested_by = 'alice'`, conn.ID))
	assert.Equal(t, 1, e.kindCount(conn.ID, core.ConnectionEventGrantRequested), "one event for the one request")

	require.NoError(t, filer.File(ctx, conn.ID, accountPrincipal(id, "wfc1:"+strings.Repeat("9", 64)), run, run))
	assert.Equal(t, 2, e.count(`SELECT count(*) FROM connection_grant_requests WHERE connection_id = $1 AND status = 'pending'`, conn.ID), "a new version asks again")

	assert.Error(t, filer.File(ctx, conn.ID, p, run, ""), "no chat, no one to name")
	assert.Error(t, filer.File(ctx, conn.ID, core.GrantPrincipal{Kind: core.GrantPrincipalWorkflow}, run, run), "an incomplete principal")
	attended := core.GrantPrincipal{Kind: core.GrantPrincipalAttendedAgent}
	assert.Error(t, filer.File(ctx, conn.ID, attended, run, run), "the attended agent is never requested")
}

// With no attendance rule wired, no call is an attended agent's, however the
// call site describes it.
func TestGrantCheck_NoAttendanceJudgeRefusesTheAttendedAgent(t *testing.T) {
	e, st := newAuditEnv(t)
	conn := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-g30")
	r := connections.NewResolver(connections.ResolverDeps{
		Owners: connections.NewOwners(e.repo.ORM()), Runs: ormstore.NewWorkflowExtStore(e.repo.ORM()), Grants: e.grants(),
		Drafts: ormstore.NewWorkflowDraftExtStore(e.repo.ORM()), Store: st, Tokens: connections.NewTokenSource(st, e.vault, e.providers, nil),
	})
	_, err := r.ForCall(context.Background(), site(e.newRun("alice"), false, true), connections.Ref{ConnectionID: conn.ID})
	notGranted(t, err, "no attendance judge")
}

// An access mode this code does not know is refused, and a use of it leaves
// its denied row.
func TestGrantCheck_UnknownAccessModeLeavesADeniedRow(t *testing.T) {
	e, st := newAuditEnv(t)
	r := e.withFiler(st, &recordingFiler{})
	conn := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-g31")
	_, err := e.raw.Exec(`ALTER TABLE connections DROP CONSTRAINT connections_access_mode_check`)
	require.NoError(t, err)
	_, err = e.raw.Exec(`UPDATE connections SET access_mode = 'future' WHERE id = $1`, conn.ID)
	require.NoError(t, err)
	ref := connections.Ref{ConnectionID: conn.ID}

	_, err = r.ForCall(context.Background(), site(e.newRun("alice"), false, true), ref)
	notGranted(t, err, "unknown mode")
	assert.Equal(t, 1, e.kindCount(conn.ID, core.ConnectionEventDenied))
	_, err = r.Usable(context.Background(), site(e.newRun("alice"), false, true), []connections.Ref{ref})
	require.NoError(t, err)
	assert.Equal(t, 1, e.kindCount(conn.ID, core.ConnectionEventDenied), "a read-only check writes no row")
}
