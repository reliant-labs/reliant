// Copyright (c) 2026 Reliant Labs
package triggers

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/ptr"
)

// The control plane reads an empty scope as every environment of the
// organization, so what Alerting sends decides whose alerts an automation
// gets (alert_scope.go).

const (
	noScopeSentence = "No alerts yet: this project has no app or repository. Reliant connects them once it has one."
	tooLargeMarker  = "more than 50 apps or more than 50 repositories"
)

func appLinks(names ...string) []core.ProjectHostedAppLink {
	var out []core.ProjectHostedAppLink
	for _, n := range names {
		out = append(out, core.ProjectHostedAppLink{ProjectID: "p", AppName: n})
	}
	return out
}

// upserts is how many receivers were written for id.
func upserts(rec *fakeReceivers, id string) int {
	n := 0
	for _, c := range rec.calls {
		if c == "upsert:"+id {
			n++
		}
	}
	return n
}

// A project whose name, repositories or apps cannot be read is not scoped by
// what could be read: nothing is sent, and no token is staged.
func TestAFailedScopeReadSendsNothing(t *testing.T) {
	down := errors.New("connection reset by peer")
	for name, fail := range map[string]func(*fakeAlertingStore){
		"project":      func(s *fakeAlertingStore) { s.projectErr = down },
		"repositories": func(s *fakeAlertingStore) { s.reposErr = down },
		"linked apps":  func(s *fakeAlertingStore) { s.linksErr = down },
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			a, rec, st := newAlertingFixture()
			tr := alertingTrigger("t", true, a.now().Add(-time.Hour))
			st.activations = []*core.Trigger{tr}
			fail(st)

			err := a.Provision(ctx, tr, true)
			require.Error(t, err)
			assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err))
			assert.Equal(t, "could not connect your organization's alerts right now; try again", svcerr.ToConnect(err).Message())
			assert.ErrorIs(t, err, down)
			assert.Equal(t, alertsNotConnected, st.failures["t"])

			_, err = a.Sweep(ctx)
			require.ErrorIs(t, err, down, "the sweep reports it and retries on the next pass")
			assert.Zero(t, upserts(rec, "t"), "nothing is sent")
			assert.Empty(t, st.pending, "no token is staged")

			st.projectErr, st.reposErr, st.linksErr = nil, nil, nil
			_, err = a.Sweep(ctx)
			require.NoError(t, err)
			assert.Equal(t, []string{"shop"}, rec.held["t"].Projects)
			assert.Empty(t, st.failures["t"])
		})
	}
}

func TestAProjectWithOnlyALinkedAppIsScopedByIt(t *testing.T) {
	a, rec, st := newAlertingFixture()
	st.project, st.repos = &core.Project{ID: "p"}, nil
	st.links = appLinks("shop")

	require.NoError(t, a.Provision(context.Background(), alertingTrigger("t", true, time.Time{}), true))
	assert.Equal(t, []string{"shop"}, rec.held["t"].Projects)
	assert.Empty(t, rec.held["t"].Repos)
}

// A name and remotes are sent as they are recorded, and the linked apps with
// them, each once.
func TestTheLinkedAppsJoinTheNameAndRemotes(t *testing.T) {
	a, rec, st := newAlertingFixture()
	st.links = appLinks("shop", "shop-admin")

	require.NoError(t, a.Provision(context.Background(), alertingTrigger("t", true, time.Time{}), true))
	assert.Equal(t, []string{"shop", "shop-admin"}, rec.held["t"].Projects)
	assert.Equal(t, []string{"git@github.com:acme/shop.git", "https://github.com/acme/infra"}, rec.held["t"].Repos)
}

// With nothing to scope by the automation may still be turned on, but it is
// not connected, says why, and the sweep connects it once there is something.
func TestAProjectWithNothingToScopeByIsNotConnected(t *testing.T) {
	for name, remote := range map[string]*string{
		"nothing at all":              nil,
		"a blank remote":              ptr.Of("  "),
		"a local path":                ptr.Of("/home/me/shop"),
		"a file URL":                  ptr.Of("file:///home/me/shop"),
		"a remote without an owner":   ptr.Of("git@example.com:shop.git"),
		"a remote that is not a repo": ptr.Of("shop"),
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			a, rec, st := newAlertingFixture()
			st.project, st.repos = &core.Project{ID: "p", RemoteURL: remote}, []*core.Repo{{RemoteURL: remote}}
			tr := alertingTrigger("t", true, a.now().Add(-time.Hour))
			st.activations = []*core.Trigger{tr}

			require.NoError(t, a.Provision(ctx, tr, false), "turning it on succeeds")
			assert.Equal(t, noScopeSentence, st.failures["t"])
			for range 3 {
				_, err := a.Sweep(ctx)
				require.NoError(t, err)
			}
			assert.Zero(t, upserts(rec, "t"), "nothing is sent")
			assert.Empty(t, st.pending, "no token is staged, on any pass")
			assert.Equal(t, noScopeSentence, st.failures["t"])

			st.links = appLinks("shop")
			_, err := a.Sweep(ctx)
			require.NoError(t, err)
			assert.Equal(t, []string{"shop"}, rec.held["t"].Projects)
			assert.Empty(t, st.failures["t"])
		})
	}
}

// A receiver such a project already has holds another scope, perhaps the
// whole organization's: it is removed, by an edit or by the sweep.
func TestTheReceiverOfAProjectWithNothingToScopeByIsRemoved(t *testing.T) {
	ctx := context.Background()
	a, rec, st := newAlertingFixture()
	st.project, st.repos = &core.Project{ID: "p"}, nil
	tr := alertingTrigger("t", true, a.now().Add(-time.Hour))
	st.activations = []*core.Trigger{tr}

	rec.held["t"] = controlplane.AutopilotReceiver{}
	require.NoError(t, a.Provision(ctx, tr, true), "an edit")
	assert.NotContains(t, rec.held, "t")

	rec.held["t"] = controlplane.AutopilotReceiver{}
	report, err := a.Sweep(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, report.Removed)
	assert.NotContains(t, rec.held, "t")
	assert.Equal(t, noScopeSentence, st.failures["t"])
}

// A receiver that cannot be removed is refused all the same: the token it
// holds ends, and the sweep goes on trying to remove it.
func TestTheTokenEndsWhereTheReceiverCannotBeRemoved(t *testing.T) {
	ctx := context.Background()
	a, rec, st := newAlertingFixture()
	st.project, st.repos = &core.Project{ID: "p"}, nil
	tr := alertingTrigger("t", true, a.now().Add(-time.Hour))
	st.activations = []*core.Trigger{tr}
	rec.held["t"] = controlplane.AutopilotReceiver{}
	rec.deleteErr = errors.New("control plane unavailable")
	st.hashes["t"] = HashWebhookToken("whk_old")

	require.NoError(t, a.Provision(ctx, tr, true))
	assert.False(t, st.opens("t", "whk_old"))

	st.tokenErr = errors.New("database is gone")
	_, err := a.Sweep(ctx)
	require.ErrorIs(t, err, rec.deleteErr)
	require.ErrorIs(t, err, st.tokenErr, "a token that could not be ended is reported")

	rec.deleteErr, st.tokenErr = nil, nil
	_, err = a.Sweep(ctx)
	require.NoError(t, err)
	assert.NotContains(t, rec.held, "t")
}

// An unconnectable scope is safe only if deletion or token invalidation
// succeeds. Otherwise the old receiver can still deliver unrelated alerts.
func TestUnconnectableCleanupRecordsWhetherDeliveryStopped(t *testing.T) {
	for _, keepPrevious := range []bool{true, false} {
		for _, attempt := range []string{"provision", "sweep"} {
			for _, safeguard := range []string{"neither", "deletion", "token invalidation"} {
				t.Run(fmt.Sprintf("keepPrevious=%t/%s/%s", keepPrevious, attempt, safeguard), func(t *testing.T) {
					ctx := context.Background()
					a, rec, st := newAlertingFixture()
					st.project, st.repos = &core.Project{ID: "p"}, nil
					tr := alertingTrigger("t", true, a.now().Add(-time.Hour))
					st.activations = []*core.Trigger{tr}
					rec.held["t"] = controlplane.AutopilotReceiver{}
					oldToken, oldHash, err := NewWebhookToken()
					require.NoError(t, err)
					st.hashes["t"] = oldHash
					if safeguard != "deletion" {
						rec.deleteErr = errors.New("control plane unavailable")
					}
					if safeguard != "token invalidation" {
						st.tokenErr = errors.New("database write failed")
					}

					if attempt == "provision" {
						err = a.Provision(ctx, tr, keepPrevious)
					} else {
						_, err = a.Sweep(ctx)
					}
					if safeguard == "neither" {
						require.Error(t, err)
						assert.ErrorIs(t, err, rec.deleteErr)
						assert.ErrorIs(t, err, st.tokenErr)
						assert.Equal(t, alertsNotConnected, st.failures["t"])
						assert.Contains(t, rec.held, "t")
						assert.True(t, st.opens("t", oldToken))
					} else {
						if attempt == "provision" || rec.deleteErr == nil {
							require.NoError(t, err)
						} else {
							require.ErrorIs(t, err, rec.deleteErr, "the sweep still reports failed deletion")
						}
						assert.Equal(t, noScopeSentence, st.failures["t"])
						if safeguard == "deletion" {
							assert.NotContains(t, rec.held, "t")
						} else {
							assert.False(t, st.opens("t", oldToken))
						}
					}
				})
			}
		}
	}
}

// Where the receiver is removed, an edit leaves the token alone, since another
// provision may be handing it over; a rotation or a fresh enable ends it.
func TestOnlyARotationEndsTheTokenOfARemovedReceiver(t *testing.T) {
	ctx := context.Background()
	a, _, st := newAlertingFixture()
	st.project, st.repos = &core.Project{ID: "p"}, nil
	tr := alertingTrigger("t", true, time.Time{})
	st.hashes["t"] = HashWebhookToken("whk_old")

	require.NoError(t, a.Provision(ctx, tr, true))
	assert.True(t, st.opens("t", "whk_old"))
	require.NoError(t, a.Provision(ctx, tr, false))
	assert.False(t, st.opens("t", "whk_old"))
}

// An app linked, moved or removed after a receiver was written is sent on the
// next pass, as is a scope an older server left as the whole organization's.
func TestSweepSendsAScopeThatChanged(t *testing.T) {
	ctx := context.Background()
	a, rec, st := newAlertingFixture()
	tr := alertingTrigger("t", true, a.now().Add(-time.Hour))
	st.activations = []*core.Trigger{tr}
	sweep := func(want int, projects ...string) {
		t.Helper()
		_, err := a.Sweep(ctx)
		require.NoError(t, err)
		assert.Equal(t, want, upserts(rec, "t"))
		assert.Equal(t, projects, rec.held["t"].Projects)
	}
	sweep(1, "shop")
	sweep(1, "shop")

	st.links = appLinks("shop-admin")
	sweep(2, "shop", "shop-admin")
	st.links = nil
	sweep(3, "shop")

	rec.held["t"] = controlplane.AutopilotReceiver{Severities: DefaultAlertSeverities}
	sweep(4, "shop")

	st.repos = append(st.repos, &core.Repo{RemoteURL: ptr.Of("https://github.com/acme/web")})
	sweep(5, "shop")
	assert.Contains(t, rec.held["t"].Repos, "https://github.com/acme/web")
}

// The control plane lists a scope trimmed, sorted, once each and with remotes
// in one spelling: that is no change, so no token is rotated.
func TestTheStoredFormOfAScopeIsNotAChange(t *testing.T) {
	ctx := context.Background()
	a, rec, st := newAlertingFixture()
	st.project = &core.Project{ID: "p", ForgeProjectName: ptr.Of(" zeta "), RemoteURL: ptr.Of("git@GitHub.com:Acme/Shop.git")}
	st.repos = []*core.Repo{
		{RemoteURL: ptr.Of("https://github.com/Acme/Shop")},
		{RemoteURL: ptr.Of("ssh://git@github.com:22/acme/infra/")},
		{RemoteURL: ptr.Of("https://token@gitlab.example.com/group/sub/app.git")},
	}
	st.links = appLinks("zeta", "alpha")
	st.activations = []*core.Trigger{alertingTrigger("t", true, a.now().Add(-time.Hour))}

	for range 3 {
		_, err := a.Sweep(ctx)
		require.NoError(t, err)
	}
	assert.Equal(t, 1, upserts(rec, "t"))
}

// The control plane refuses a whole receiver over one value it cannot store,
// so that value is left out and the rest are sent.
func TestAValueTheControlPlaneCannotStoreIsLeftOut(t *testing.T) {
	a, rec, st := newAlertingFixture()
	st.project = &core.Project{ID: "p", ForgeProjectName: ptr.Of("my shop")}
	st.repos = []*core.Repo{
		{RemoteURL: ptr.Of("git@github.com:acme/shop.git")},
		{RemoteURL: ptr.Of("git@example.com:mirror.git")},
		{RemoteURL: ptr.Of("https://github.com/acme/a repo")},
		{RemoteURL: ptr.Of("/srv/git/acme/shop")},
	}
	st.links = appLinks("shop")

	require.NoError(t, a.Provision(context.Background(), alertingTrigger("t", true, time.Time{}), true))
	assert.Equal(t, []string{"shop"}, rec.held["t"].Projects)
	assert.Equal(t, []string{"git@github.com:acme/shop.git"}, rec.held["t"].Repos)
}

// More than the control plane stores is never cut short: the automation is
// not connected, and says why.
func TestAScopeTooLargeToStoreIsNotConnected(t *testing.T) {
	ctx := context.Background()
	a, rec, st := newAlertingFixture()
	var names []string
	for i := range 50 {
		names = append(names, fmt.Sprintf("app-%02d", i))
	}
	st.project, st.repos = &core.Project{ID: "p"}, nil
	st.links = appLinks(names...)
	tr := alertingTrigger("t", true, a.now().Add(-time.Hour))

	require.NoError(t, a.Provision(ctx, tr, true))
	assert.Len(t, rec.held["t"].Projects, 50)

	st.links = appLinks(append(names, "one-more")...)
	require.NoError(t, a.Provision(ctx, tr, true))
	assert.NotContains(t, rec.held, "t")
	assert.Contains(t, st.failures["t"], tooLargeMarker)
}
