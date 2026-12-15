// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/ptr"
)

// fakeReceivers is the control plane's receiver set.
type fakeReceivers struct {
	held      map[string]controlplane.AutopilotReceiver
	upsertErr error
	calls     []string // "list", "upsert:<id>", "delete:<id>"
}

func (f *fakeReceivers) UpsertAutopilotReceiver(_ context.Context, r controlplane.AutopilotReceiver) error {
	f.calls = append(f.calls, "upsert:"+r.ActivationID)
	if f.upsertErr != nil {
		return f.upsertErr
	}
	f.held[r.ActivationID] = r
	return nil
}

func (f *fakeReceivers) DeleteAutopilotReceiver(_ context.Context, id string) error {
	f.calls = append(f.calls, "delete:"+id)
	delete(f.held, id)
	return nil
}

func (f *fakeReceivers) ListAutopilotReceivers(context.Context) ([]controlplane.ListedAutopilotReceiver, error) {
	f.calls = append(f.calls, "list")
	var out []controlplane.ListedAutopilotReceiver
	for _, id := range f.ids() {
		out = append(out, controlplane.ListedAutopilotReceiver{ActivationID: id, Severities: f.held[id].Severities})
	}
	return out, nil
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
	hashes      map[string][]byte
	pending     map[string][]byte
	activations []*core.Trigger
	project     *core.Project
	repos       []*core.Repo
	locked      bool
	listed      *[]string // the receivers' call log, to order the two listings
	// promoteFails fails that many SetTriggerWebhookTokenHash calls.
	promoteFails int
}

func (s *fakeAlertingStore) SetTriggerWebhookPendingTokenHash(_ context.Context, id string, h []byte) error {
	s.pending[id] = h
	return nil
}

func (s *fakeAlertingStore) SetTriggerWebhookTokenHash(_ context.Context, id string, h []byte) error {
	if s.promoteFails > 0 {
		s.promoteFails--
		return errors.New("connection reset by peer")
	}
	s.hashes[id] = h
	delete(s.pending, id)
	return nil
}

func (s *fakeAlertingStore) GetTriggerWebhookCredentials(_ context.Context, id string) (*core.TriggerWebhookCredentials, error) {
	return &core.TriggerWebhookCredentials{TokenHash: s.hashes[id], PendingTokenHash: s.pending[id]}, nil
}

// opens reports whether token opens id as the webhook receiver checks it:
// the current token or the pending one.
func (s *fakeAlertingStore) opens(id, token string) bool {
	return WebhookTokenMatches(s.hashes[id], token) || WebhookTokenMatches(s.pending[id], token)
}
func (s *fakeAlertingStore) GetProject(context.Context, string) (*core.Project, error) {
	return s.project, nil
}
func (s *fakeAlertingStore) ListReposByProject(context.Context, string) ([]*core.Repo, error) {
	return s.repos, nil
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
	st := &fakeAlertingStore{hashes: map[string][]byte{}, pending: map[string][]byte{}, listed: &rec.calls,
		project: &core.Project{ID: "p", ForgeProjectName: ptr.Of("shop"), RemoteURL: ptr.Of("git@github.com:acme/shop.git")},
		repos:   []*core.Repo{{RemoteURL: ptr.Of("git@github.com:acme/shop.git")}, {RemoteURL: ptr.Of("https://github.com/acme/infra")}, {}},
	}
	a := NewAlerting(AlertingDeps{Receivers: rec, Store: st, Locker: fakeAlertingLocker{held: &st.locked}, PublicURL: "https://api.example.com/"})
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
	require.NoError(t, a.Provision(context.Background(), alertingTrigger("t1", true, time.Time{})))
	got := rec.held["t1"]
	assert.Equal(t, "u-t1", got.UserID)
	assert.Equal(t, "https://api.example.com/hooks/t1", got.URL, "no token in the URL")
	assert.Equal(t, []string{"shop"}, got.Projects)
	assert.Equal(t, []string{"git@github.com:acme/shop.git", "https://github.com/acme/infra"}, got.Repos, "each remote once")
	assert.True(t, WebhookTokenMatches(st.hashes["t1"], got.Token), "the stored hash opens the token the control plane holds")
	assert.Equal(t, DefaultAlertSeverities, got.Severities, "no severities declared: the default, sent explicitly")

	declared := alertingTrigger("t2", true, time.Time{})
	declared.Config = []byte(`{"source":"alerting","severities":["critical","warning"]}`)
	require.NoError(t, a.Provision(context.Background(), declared))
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
		"changed":   {Severities: []string{"critical", "error"}},
		"same":      {Severities: []string{"error", "critical", "warning"}},
		"in-grace":  {Severities: []string{"critical", "error"}},
		"unknown":   {},
		"defaulted": {Severities: []string{"critical", "error"}},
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
	require.Error(t, a.Provision(context.Background(), alertingTrigger("t1", true, time.Time{})))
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
	assert.True(t, WebhookTokenMatches(st.hashes["t"], rec.held["t"].Token), "the stored token is the one the control plane holds")
	assert.Empty(t, st.pending, "promoted")

	upserts := len(rec.calls)
	rep, err = a.Sweep(context.Background())
	require.NoError(t, err)
	assert.Zero(t, rep.Unpromoted+rep.Refiltered+rep.Provisioned)
	assert.Equal(t, upserts+2, len(rec.calls), "converged: only the two listings, no rotation")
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
			err := a.Provision(context.Background(), alertingTrigger("t1", true, time.Time{}))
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
	rec.held = map[string]controlplane.AutopilotReceiver{"kept": {}, "gone": {}, "paused": {}, "plain-now": {}}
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
