// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/vault"
)

// fakeReceivers is the control plane's receiver set.
type fakeReceivers struct {
	held      map[string]controlplane.AutopilotReceiver
	upsertErr error
	// appliedErr is an upsert error returned AFTER the receiver was
	// written: a response lost on the way back.
	appliedErr error
	deleteErr  error
	calls      []string // "list", "upsert:<id>", "delete:<id>"
}

func (f *fakeReceivers) UpsertAutopilotReceiver(_ context.Context, r controlplane.AutopilotReceiver) error {
	f.calls = append(f.calls, "upsert:"+r.ActivationID)
	if f.upsertErr != nil {
		return f.upsertErr
	}
	f.held[r.ActivationID] = r
	return f.appliedErr
}

func (f *fakeReceivers) DeleteAutopilotReceiver(_ context.Context, id string) error {
	f.calls = append(f.calls, "delete:"+id)
	if f.deleteErr != nil {
		return f.deleteErr
	}
	delete(f.held, id)
	return nil
}

func (f *fakeReceivers) ListAutopilotReceivers(context.Context) ([]controlplane.ListedAutopilotReceiver, error) {
	f.calls = append(f.calls, "list")
	var out []controlplane.ListedAutopilotReceiver
	for _, id := range f.ids() {
		r := f.held[id]
		var repos []string
		for _, u := range r.Repos {
			if c := release.CanonicalRepo(u); c != "" {
				repos = append(repos, c)
			}
		}
		out = append(out, controlplane.ListedAutopilotReceiver{ActivationID: id, Severities: r.Severities,
			Projects: storedList(r.Projects), Repos: storedList(repos)})
	}
	return out, nil
}

// storedList is a scope list as the control plane stores it: trimmed, once
// each, sorted.
func storedList(in []string) []string {
	var out []string
	for _, v := range in {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// fixtureScope is r holding the scope of newAlertingFixture's project.
func fixtureScope(r controlplane.AutopilotReceiver) controlplane.AutopilotReceiver {
	r.Projects = []string{"shop"}
	r.Repos = []string{"git@github.com:acme/shop.git", "https://github.com/acme/infra"}
	return r
}

// ids are the held receivers' activation ids, sorted.
func (f *fakeReceivers) ids() []string {
	var ids []string
	for id := range f.held {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

type fakeAlertingStore struct {
	hashes        map[string][]byte
	pending       map[string][]byte
	pendingSealed map[string][]byte
	activations   []*core.Trigger
	project       *core.Project
	repos         []*core.Repo
	links         []core.ProjectHostedAppLink
	// projectErr, reposErr and linksErr fail that read.
	projectErr, reposErr, linksErr error
	tokenErr                       error // fails SetTriggerWebhookTokenHash
	locked                         bool
	listed                         *[]string // the receivers' call log, to order the two listings
	// promoteFails fails that many PromoteTriggerWebhookPendingToken calls.
	promoteFails int
	// beforeStage runs before a staging write: another provision racing.
	beforeStage func()
	// failures is the sentence recorded for each trigger, "" for a connection
	// that worked. connErr fails every read and write of them, recordErr only
	// the write.
	failures  map[string]string
	connErr   error
	recordErr error
	// endsOld is the triggers a token was staged for that ends the old one.
	endsOld map[string]bool
}

func (s *fakeAlertingStore) AlertConnectionClock(context.Context) (time.Time, error) {
	return time.Now(), s.connErr
}

func (s *fakeAlertingStore) RecordAlertConnection(ctx context.Context, id string, _ time.Time, failure string) (core.AlertConnectionWrite, error) {
	if err := errors.Join(s.connErr, s.recordErr, ctx.Err()); err != nil {
		return core.AlertConnectionWrite{}, err
	}
	s.failures[id] = failure
	return core.AlertConnectionWrite{After: &core.AlertConnectionState{}}, nil
}

func (s *fakeAlertingStore) ForgetAlertConnections(context.Context) error { return s.connErr }

func (s *fakeAlertingStore) ListFailedAlertConnections(context.Context) ([]string, error) {
	var ids []string
	for id, failure := range s.failures {
		if failure != "" {
			ids = append(ids, id)
		}
	}
	return ids, s.connErr
}

func (s *fakeAlertingStore) StageTriggerWebhookPendingToken(_ context.Context, id string, h, sealed []byte, keepPrevious bool) (bool, error) {
	if s.beforeStage != nil {
		s.beforeStage()
		s.beforeStage = nil
	}
	if !keepPrevious {
		s.endsOld[id] = true
	}
	if s.pending[id] != nil {
		return false, nil
	}
	s.pending[id], s.pendingSealed[id] = h, sealed
	return true, nil
}

func (s *fakeAlertingStore) PromoteTriggerWebhookPendingToken(_ context.Context, id string, h []byte) error {
	if s.promoteFails > 0 {
		s.promoteFails--
		return errors.New("connection reset by peer")
	}
	if !bytes.Equal(s.pending[id], h) {
		return nil
	}
	s.hashes[id] = h
	delete(s.pending, id)
	delete(s.pendingSealed, id)
	return nil
}

func (s *fakeAlertingStore) GetTriggerWebhookCredentials(_ context.Context, id string) (*core.TriggerWebhookCredentials, error) {
	return &core.TriggerWebhookCredentials{TokenHash: s.hashes[id], PendingTokenHash: s.pending[id],
		PendingTokenSealed: s.pendingSealed[id]}, nil
}

// fakeSealer seals reversibly, bound to the tenant and aad like the vault.
type fakeSealer struct{ openErr error }

func (fakeSealer) Seal(_ context.Context, tenant vault.Tenant, plaintext, aad []byte) ([]byte, error) {
	return append([]byte(tenant.ID+"|"+string(aad)+"|"), plaintext...), nil
}

func (f fakeSealer) Open(_ context.Context, tenant vault.Tenant, ciphertext, aad []byte) ([]byte, error) {
	if f.openErr != nil {
		return nil, f.openErr
	}
	prefix := []byte(tenant.ID + "|" + string(aad) + "|")
	if !bytes.HasPrefix(ciphertext, prefix) {
		return nil, errors.New("vault: message authentication failed")
	}
	return bytes.Clone(ciphertext[len(prefix):]), nil
}

// opens reports whether token opens id as the webhook receiver checks it:
// the current token or the pending one.
func (s *fakeAlertingStore) opens(id, token string) bool {
	return WebhookTokenMatches(s.hashes[id], token) || WebhookTokenMatches(s.pending[id], token)
}
func (s *fakeAlertingStore) GetProject(context.Context, string) (*core.Project, error) {
	return s.project, s.projectErr
}
func (s *fakeAlertingStore) ListReposByProject(context.Context, string) ([]*core.Repo, error) {
	return s.repos, s.reposErr
}
func (s *fakeAlertingStore) ListProjectHostedAppLinks(context.Context, []string) ([]core.ProjectHostedAppLink, error) {
	return s.links, s.linksErr
}
func (s *fakeAlertingStore) SetTriggerWebhookTokenHash(_ context.Context, id string, h []byte) error {
	if s.tokenErr != nil {
		return s.tokenErr
	}
	s.hashes[id] = h
	delete(s.pending, id)
	delete(s.pendingSealed, id)
	return nil
}
func (s *fakeAlertingStore) ListAllWorkflowTriggerActivations(context.Context) ([]*core.Trigger, error) {
	*s.listed = append(*s.listed, "activations")
	return s.activations, nil
}

// fakeAlertingLocker is the leader election: held means another replica has it.
type fakeAlertingLocker struct{ held *bool }

func (l fakeAlertingLocker) TryLock(context.Context, dblock.Key) (func(), bool, error) {
	return func() {}, !*l.held, nil
}

func alertingTrigger(id string, enabled bool, updated time.Time) *core.Trigger {
	return &core.Trigger{ID: id, UserID: "u-" + id, ProjectID: "p", Kind: core.TriggerKindWebhook, Enabled: enabled,
		Config: []byte(`{"source":"alerting"}`), WorkflowTrigger: ptr.Of("alerts"), UpdatedAt: updated}
}

func newAlertingFixture() (*Alerting, *fakeReceivers, *fakeAlertingStore) {
	rec := &fakeReceivers{held: map[string]controlplane.AutopilotReceiver{}}
	st := &fakeAlertingStore{hashes: map[string][]byte{}, pending: map[string][]byte{}, pendingSealed: map[string][]byte{},
		failures: map[string]string{}, endsOld: map[string]bool{},
		listed:  &rec.calls,
		project: &core.Project{ID: "p", ForgeProjectName: ptr.Of("shop"), RemoteURL: ptr.Of("git@github.com:acme/shop.git")},
		repos:   []*core.Repo{{RemoteURL: ptr.Of("git@github.com:acme/shop.git")}, {RemoteURL: ptr.Of("https://github.com/acme/infra")}, {}},
	}
	a := NewAlerting(AlertingDeps{Receivers: rec, Store: st, Sealer: fakeSealer{}, Locker: fakeAlertingLocker{held: &st.locked},
		PublicURL: "https://api.example.com/"})
	a.now = func() time.Time { return time.Date(2026, 10, 21, 12, 0, 0, 0, time.UTC) }
	return a, rec, st
}

func TestIsAlertingWebhook(t *testing.T) {
	assert.True(t, IsAlertingWebhook(alertingTrigger("t", true, time.Time{})))
	assert.False(t, IsAlertingWebhook(&core.Trigger{Kind: core.TriggerKindWebhook, Config: []byte(`{}`)}))
	assert.False(t, IsAlertingWebhook(&core.Trigger{Kind: core.TriggerKindSchedule, Config: []byte(`{"source":"alerting"}`)}))
	assert.False(t, (*Alerting)(nil).Manages(alertingTrigger("t", true, time.Time{})), "no control plane manages nothing")
}

// Provision hands the control plane the trigger's URL, a fresh token and its
// project's scope, and stores the hash of exactly that token.
func TestProvisionHandsTheTokenToTheControlPlaneAndStoresItsHash(t *testing.T) {
	a, rec, st := newAlertingFixture()
	require.NoError(t, a.Provision(context.Background(), alertingTrigger("t1", true, time.Time{}), true))
	got := rec.held["t1"]
	assert.Equal(t, "u-t1", got.UserID)
	assert.Equal(t, "https://api.example.com/hooks/t1", got.URL, "no token in the URL")
	assert.Equal(t, []string{"shop"}, got.Projects)
	assert.Equal(t, []string{"git@github.com:acme/shop.git", "https://github.com/acme/infra"}, got.Repos, "each remote once")
	assert.True(t, WebhookTokenMatches(st.hashes["t1"], got.Token), "the stored hash opens the token the control plane holds")
	assert.Equal(t, DefaultAlertSeverities, got.Severities, "no severities declared: the default, sent explicitly")

	declared := alertingTrigger("t2", true, time.Time{})
	declared.Config = []byte(`{"source":"alerting","severities":["critical","warning"]}`)
	require.NoError(t, a.Provision(context.Background(), declared, true))
	assert.Equal(t, []string{"critical", "warning"}, rec.held["t2"].Severities, "the declared severities")
}

// A receiver that delivers other severities than its declaration now asks
// for is re-provisioned once the grace has passed; one whose severities the
// control plane did not report is left alone, never churned every pass.
func TestSweepReprovisionsAReceiverWhoseSeveritiesChanged(t *testing.T) {
	a, rec, st := newAlertingFixture()
	old := a.now().Add(-time.Hour)
	recent := a.now().Add(-time.Minute)
	withSeverities := func(id string, updated time.Time, severities string) *core.Trigger {
		tr := alertingTrigger(id, true, updated)
		tr.Config = []byte(`{"source":"alerting","severities":` + severities + `}`)
		return tr
	}
	rec.held = map[string]controlplane.AutopilotReceiver{
		"changed":   fixtureScope(controlplane.AutopilotReceiver{Severities: []string{"critical", "error"}}),
		"same":      fixtureScope(controlplane.AutopilotReceiver{Severities: []string{"error", "critical", "warning"}}),
		"in-grace":  fixtureScope(controlplane.AutopilotReceiver{Severities: []string{"critical", "error"}}),
		"unknown":   fixtureScope(controlplane.AutopilotReceiver{}),
		"defaulted": fixtureScope(controlplane.AutopilotReceiver{Severities: []string{"critical", "error"}}),
	}
	st.activations = []*core.Trigger{
		withSeverities("changed", old, `["*"]`),
		withSeverities("same", old, `["critical","error","warning"]`),
		withSeverities("in-grace", recent, `["warning"]`),
		withSeverities("unknown", old, `["warning"]`),
		alertingTrigger("defaulted", true, old),
	}

	rep, err := a.Sweep(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, rep.Refiltered)
	assert.Zero(t, rep.Provisioned+rep.Removed)
	assert.Equal(t, []string{"*"}, rec.held["changed"].Severities)
	assert.Contains(t, st.hashes, "changed", "the re-provisioned receiver's new token is stored")
	assert.Equal(t, []string{"critical", "error"}, rec.held["in-grace"].Severities, "inside the grace")
	assert.Equal(t, []string{"list", "activations", "upsert:changed"}, rec.calls)
}

// A refused provision leaves the stored token alone, so a receiver the
// control plane already had keeps working.
func TestARefusedProvisionKeepsTheCurrentToken(t *testing.T) {
	a, rec, st := newAlertingFixture()
	rec.upsertErr = errors.New("down")
	st.hashes["t1"] = []byte("current")
	require.Error(t, a.Provision(context.Background(), alertingTrigger("t1", true, time.Time{}), true))
	assert.Equal(t, []byte("current"), st.hashes["t1"])
}

// A refilter whose control-plane write lands but whose token write fails
// leaves delivery authenticated by the pending token, and the next sweep
// re-provisions it until the token the control plane holds is the stored
// one; after that it is left alone.
func TestARefilterWhoseTokenWriteFailsIsRestoredByTheNextSweep(t *testing.T) {
	a, rec, st := newAlertingFixture()
	tr := alertingTrigger("t", true, a.now().Add(-time.Hour))
	tr.Config = []byte(`{"source":"alerting","severities":["warning"]}`)
	st.activations = []*core.Trigger{tr}
	rec.held["t"] = controlplane.AutopilotReceiver{ActivationID: "t", Token: "whk_old", Severities: []string{"critical", "error"}}
	st.hashes["t"] = HashWebhookToken("whk_old")
	st.promoteFails = 1

	_, err := a.Sweep(context.Background())
	require.Error(t, err, "the failed token write is reported")
	delivered := rec.held["t"].Token
	assert.NotEqual(t, "whk_old", delivered, "the control plane took the new token")
	assert.Equal(t, []string{"warning"}, rec.held["t"].Severities)
	assert.False(t, WebhookTokenMatches(st.hashes["t"], delivered), "the promotion failed")
	assert.True(t, st.opens("t", delivered), "the pending token still authenticates the control plane's deliveries")

	rep, err := a.Sweep(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, rep.Unpromoted)
	assert.Zero(t, rep.Refiltered+rep.Provisioned)
	assert.Equal(t, delivered, rec.held["t"].Token, "the retry hands over the same pending token")
	assert.True(t, WebhookTokenMatches(st.hashes["t"], delivered), "the stored token is the one the control plane holds")
	assert.Empty(t, st.pending, "promoted")
	assert.Empty(t, st.pendingSealed, "the sealed copy goes with it")

	upserts := len(rec.calls)
	rep, err = a.Sweep(context.Background())
	require.NoError(t, err)
	assert.Zero(t, rep.Unpromoted+rep.Refiltered+rep.Provisioned)
	assert.Equal(t, upserts+2, len(rec.calls), "converged: only the two listings, no rotation")
}

// The review's case: the control plane took token B, its promotion failed,
// and the retry's handover fails too. The control plane still sends B, which
// must stay accepted through every failed retry until one completes.
func TestARetryWhoseHandoverFailsKeepsTheHeldTokenAccepted(t *testing.T) {
	ctx := context.Background()
	a, rec, st := newAlertingFixture()
	tr := alertingTrigger("t", true, a.now().Add(-time.Hour))
	rec.held["t"] = controlplane.AutopilotReceiver{ActivationID: "t", Token: "whk_a"}
	st.hashes["t"] = HashWebhookToken("whk_a")

	st.promoteFails = 1
	require.Error(t, a.Provision(ctx, tr, true))
	b := rec.held["t"].Token
	require.NotEqual(t, "whk_a", b)
	require.True(t, st.opens("t", b))

	rec.upsertErr = errors.New("dial tcp 10.0.0.7:443: connection refused")
	for range 3 {
		require.Error(t, a.Provision(ctx, tr, true))
		assert.Equal(t, b, rec.held["t"].Token, "the control plane was not changed")
		assert.True(t, st.opens("t", b), "the token the control plane holds is still accepted")
	}

	rec.upsertErr = nil
	require.NoError(t, a.Provision(ctx, tr, true))
	assert.Equal(t, b, rec.held["t"].Token, "the completing retry hands over that same token")
	assert.True(t, WebhookTokenMatches(st.hashes["t"], b))
	assert.Empty(t, st.pending)
}

// The first handover failed, so the control plane still holds the current
// token A and the pending one was never applied. Both stay accepted while
// retries fail, whether a retry's failure left the control plane unchanged
// or applied the token and lost the answer; the one that completes promotes
// exactly what the control plane holds.
func TestARetryAfterAFailedFirstHandoverKeepsTheHeldTokenAccepted(t *testing.T) {
	ctx := context.Background()
	a, rec, st := newAlertingFixture()
	tr := alertingTrigger("t", true, a.now().Add(-time.Hour))
	rec.held["t"] = controlplane.AutopilotReceiver{ActivationID: "t", Token: "whk_a"}
	st.hashes["t"] = HashWebhookToken("whk_a")

	rec.upsertErr = errors.New("down")
	require.Error(t, a.Provision(ctx, tr, true))
	staged := st.pending["t"]
	require.NotNil(t, staged)
	assert.True(t, st.opens("t", "whk_a"), "the control plane's token is still the current one")

	require.Error(t, a.Provision(ctx, tr, true))
	assert.Equal(t, staged, st.pending["t"], "a retry stages no third token")
	assert.True(t, st.opens("t", "whk_a"))

	rec.upsertErr, rec.appliedErr = nil, errors.New("context deadline exceeded")
	require.Error(t, a.Provision(ctx, tr, true))
	assert.True(t, WebhookTokenMatches(staged, rec.held["t"].Token), "applied with the pending token")
	assert.True(t, st.opens("t", rec.held["t"].Token), "and it is accepted")

	rec.appliedErr = nil
	require.NoError(t, a.Provision(ctx, tr, true))
	assert.True(t, WebhookTokenMatches(st.hashes["t"], rec.held["t"].Token))
	assert.Equal(t, staged, st.hashes["t"])
	assert.Empty(t, st.pending)
}

// A provision that loses the staging race to another hands over the
// winner's token, so the two never leave the control plane with a token
// neither stored hash accepts.
func TestAProvisionThatLosesTheStagingRaceHandsOverTheWinnersToken(t *testing.T) {
	ctx := context.Background()
	a, rec, st := newAlertingFixture()
	tr := alertingTrigger("t", true, a.now().Add(-time.Hour))
	winner, winnerHash, err := NewWebhookToken()
	require.NoError(t, err)
	st.beforeStage = func() {
		sealed, err := fakeSealer{}.Seal(ctx, vault.UserTenant(tr.UserID), []byte(winner), WebhookPendingTokenAAD(tr.ID))
		require.NoError(t, err)
		st.pending["t"], st.pendingSealed["t"] = winnerHash, sealed
	}
	require.NoError(t, a.Provision(ctx, tr, true))
	assert.Equal(t, winner, rec.held["t"].Token)
	assert.Equal(t, winnerHash, st.hashes["t"])
}

// A pending token that cannot be opened is never replaced: the provision
// fails before the control plane is touched, and both tokens stay accepted.
func TestAPendingTokenThatCannotBeOpenedIsKept(t *testing.T) {
	ctx := context.Background()
	a, rec, st := newAlertingFixture()
	tr := alertingTrigger("t", true, a.now().Add(-time.Hour))
	st.hashes["t"] = HashWebhookToken("whk_a")
	st.pending["t"], st.pendingSealed["t"] = HashWebhookToken("whk_b"), []byte("sealed")
	a.sealer = fakeSealer{openErr: errors.New("vault: key unavailable")}

	require.Error(t, a.Provision(ctx, tr, true))
	assert.NotContains(t, rec.calls, "upsert:t")
	assert.True(t, st.opens("t", "whk_a"))
	assert.True(t, st.opens("t", "whk_b"))
}

// A failed provision is the svcerr kind the person enabling is told, and the
// control plane's own error is kept as its cause, never forwarded.
func TestProvisionFailuresAreWhatThePersonEnablingIsTold(t *testing.T) {
	cases := map[string]struct {
		err  error
		code connect.Code
		msg  string
	}{
		"no organization": {&controlplane.AutopilotError{Code: "failed_precondition", Reason: controlplane.ReasonAutopilotNoOrg},
			connect.CodeFailedPrecondition, "on-call receives your organization's alerts, and your account belongs to no organization yet"},
		"unsupported": {controlplane.ErrAutopilotUnsupported, connect.CodeUnavailable, "this deployment's control plane cannot deliver alerts to automations yet"},
		"refused":     {&controlplane.AutopilotError{Code: "invalid_argument", Message: "bad scope"}, connect.CodeUnavailable, "could not connect your organization's alerts: bad scope"},
		"down":        {errors.New("dial tcp 10.0.0.7:443: connection refused"), connect.CodeUnavailable, "could not connect your organization's alerts right now; try again"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			a, rec, _ := newAlertingFixture()
			rec.upsertErr = c.err
			err := a.Provision(context.Background(), alertingTrigger("t1", true, time.Time{}), true)
			require.Error(t, err)
			assert.Equal(t, c.code, svcerr.Code(err))
			assert.Equal(t, c.msg, svcerr.ToConnect(err).Message())
			assert.ErrorIs(t, err, c.err, "the cause stays reachable for the server")
		})
	}
}

func TestSweepConvergesReceiversOntoEnabledAlertingActivations(t *testing.T) {
	a, rec, st := newAlertingFixture()
	old := a.now().Add(-time.Hour)
	recent := a.now().Add(-time.Minute)
	rec.held = map[string]controlplane.AutopilotReceiver{"kept": fixtureScope(controlplane.AutopilotReceiver{}), "gone": {}, "paused": {}, "plain-now": {}}
	plain := alertingTrigger("plain-now", true, old)
	plain.Config = []byte(`{}`) // its declaration no longer says source: alerting
	st.activations = []*core.Trigger{
		alertingTrigger("kept", true, old),
		alertingTrigger("paused", false, old),
		plain,
		alertingTrigger("missing", true, old),
		alertingTrigger("just-enabled", true, recent),
	}

	rep, err := a.Sweep(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 3, rep.Removed, "gone, paused and plain-now")
	assert.Equal(t, 1, rep.Provisioned, "missing")
	assert.Equal(t, []string{"kept", "missing"}, rec.ids(), "just-enabled is inside the grace its own enable is still writing in")
	assert.NotContains(t, rec.calls, "upsert:kept", "one that holds its project's scope is left alone")
	assert.Equal(t, "list", rec.calls[0], "receivers are listed before the activations")
	assert.Equal(t, "activations", rec.calls[1])
}

func TestSweepSkipsWhenAnotherReplicaHoldsIt(t *testing.T) {
	a, rec, st := newAlertingFixture()
	st.locked = true
	rep, err := a.Sweep(context.Background())
	require.NoError(t, err)
	assert.True(t, rep.Skipped)
	assert.Empty(t, rec.calls)
}

// An owner with no organization yet is not an error the sweep repeats every
// minute: there is nothing to receive.
func TestSweepLeavesAnOrglessOwnerQuietly(t *testing.T) {
	a, rec, st := newAlertingFixture()
	rec.upsertErr = &controlplane.AutopilotError{Code: "failed_precondition", Reason: controlplane.ReasonAutopilotNoOrg}
	st.activations = []*core.Trigger{alertingTrigger("t", true, a.now().Add(-time.Hour))}
	rep, err := a.Sweep(context.Background())
	require.NoError(t, err)
	assert.Zero(t, rep.Provisioned)
	assert.Empty(t, st.hashes, "a refused provision stores no token")
	assert.Equal(t, alertsNoOrg, st.failures["t"], "its owner is told")
}

// A stored alerting webhook renders its severities back.
func TestAlertingWebhookRendersItsSeverities(t *testing.T) {
	tr := alertingTrigger("t", true, time.Time{})
	tr.Config = []byte(`{"source":"alerting","severities":["critical","warning"]}`)
	var out reliantv1.Trigger
	require.NoError(t, sourceToProto(tr, &out))
	assert.Equal(t, "alerting", out.GetWebhook().GetSource())
	assert.Equal(t, []string{"critical", "warning"}, out.GetWebhook().GetSeverities())
}

// A rotation ends the old token also when it hands over a token an earlier
// renewal left pending; a renewal never undoes that.
func TestARotationEndsTheOldTokenWhatWasPending(t *testing.T) {
	ctx := context.Background()
	a, rec, st := newAlertingFixture()
	tr := alertingTrigger("t", true, time.Time{})
	rec.upsertErr = errors.New("down")
	require.Error(t, a.Provision(ctx, tr, true))
	pending := st.pending["t"]
	require.NotEmpty(t, pending)
	require.False(t, st.endsOld["t"])

	require.Error(t, a.Provision(ctx, tr, false))
	assert.Equal(t, pending, st.pending["t"], "the same token is handed over")
	assert.True(t, st.endsOld["t"])
}

// The sweep renews a connection that is there; one that is missing was off, or
// never made, and its old token ends.
func TestSweepKeepsTheOldTokenOnlyOfAConnectionThatIsThere(t *testing.T) {
	a, rec, st := newAlertingFixture()
	old := a.now().Add(-time.Hour)
	renewed := alertingTrigger("renewed", true, old)
	renewed.Config = []byte(`{"source":"alerting","severities":["warning"]}`)
	rec.held["renewed"] = controlplane.AutopilotReceiver{Severities: []string{"critical"}}
	st.activations = []*core.Trigger{renewed, alertingTrigger("missing", true, old)}
	_, err := a.Sweep(context.Background())
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"missing": true}, st.endsOld)
}
