// Copyright (c) 2025 Reliant Labs
package webhook

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// A resource-keyed event (a GitHub event about a repository) routes ONLY by
// fresh access grants: one org installation reaches many users, and each
// user's triggers see only the repositories that user can see. The
// connection-account path is not consulted for it at all — an installation
// in common is not access to a repository.
func TestResourceKeyedEventsRouteOnlyByAccess(t *testing.T) {
	env := newEventsEnv(t, "https://api.example.com")
	alice := integrationTrigger(t, "alice-issues", "alice", core.IntegrationConfig{Events: []string{"issues.*"}}, "")
	bob := integrationTrigger(t, "bob-issues", "bob", core.IntegrationConfig{Events: []string{"issues.opened"}}, "")
	carol := integrationTrigger(t, "carol-issues", "carol", core.IntegrationConfig{Events: []string{"issues.opened"}}, "")
	aliceOtherRepo := integrationTrigger(t, "alice-other", "alice", core.IntegrationConfig{
		Events: []string{"issues.opened"}, Match: map[string]string{"repository": "acme/other"},
	}, "")
	// Every trigger's CONNECTION covers installation 100 — the account path
	// alone would route all of them.
	for _, tr := range []*core.Trigger{alice, bob, carol, aliceOtherRepo} {
		env.route(tr, "100", core.ConnectionStatusActive)
	}
	env.store.grantAccess("alice", "100", "repo-1", "11")
	env.store.grantAccess("bob", "100", "repo-1", "22")
	// carol is in the installation but cannot see repo-1.
	env.store.grantAccess("carol", "100", "repo-2", "33")

	ev := issueOpened("delivery-1", "100", "acme/app")
	ev.Resource = "repo-1"
	rec := env.deliver(t, ev)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"alice-issues", "bob-issues"}, env.intake.triggerIDs(),
		"carol cannot see the repository, and alice's other trigger matches another repository")
	for _, a := range env.intake.all() {
		assert.Equal(t, "repo-1", a.Event.Payload["resource"])
	}
}

// Revocations in a delivery are applied BEFORE its events route, so a
// repository removed from an installation stops routing in the same request.
func TestRevocationsApplyBeforeRouting(t *testing.T) {
	env := newEventsEnv(t, "https://api.example.com")
	alice := integrationTrigger(t, "alice-issues", "alice", core.IntegrationConfig{Events: []string{"*"}}, "")
	env.route(alice, "100", core.ConnectionStatusActive)
	env.store.grantAccess("alice", "100", "repo-1", "11")

	ev := issueOpened("delivery-1", "100", "acme/app")
	ev.Resource = "repo-1"
	ev.Revoke = []core.IntegrationAccessRevocation{{AccountKey: "100", ResourceKey: "repo-1"}}
	rec := env.deliver(t, ev)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, env.intake.all())
	assert.Equal(t, []core.IntegrationAccessRevocation{{AccountKey: "100", ResourceKey: "repo-1"}}, env.store.revocations)
}

// A revocation that names neither an account nor a subject would wipe every
// user's access; the receiver refuses to apply it (and still acks).
func TestUnscopedRevocationIsIgnored(t *testing.T) {
	env := newEventsEnv(t, "https://api.example.com")
	env.store.grantAccess("alice", "100", "repo-1", "11")
	ev := TestDelivery{Revoke: []core.IntegrationAccessRevocation{{ResourceKey: "repo-1"}}}
	rec := env.deliver(t, ev)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, env.store.revocations)
}

// Events without a resource keep the connection-account routing.
func TestAccountKeyedEventsStillRouteByConnection(t *testing.T) {
	env := newEventsEnv(t, "https://api.example.com")
	env.route(integrationTrigger(t, "t1", "alice", core.IntegrationConfig{Events: []string{"issues.opened"}}, ""), "100", core.ConnectionStatusActive)
	rec := env.deliver(t, issueOpened("d", "100", "acme/app"))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []string{"t1"}, env.intake.triggerIDs())
	assert.Zero(t, env.store.accessQueries)
}

// The typed scope narrows the access-gated path too: a user's access to a
// repository is necessary, and the activation's own scope is also required.
func TestAccessRoutedEventsAreScopedByInput(t *testing.T) {
	env := newEventsEnv(t, "https://api.example.com")
	scoped := func(id, user string, any map[string][]string) *core.Trigger {
		return integrationTrigger(t, id, user, core.IntegrationConfig{
			Events: []string{"issues.opened"}, MatchInput: map[string]string{"repository": "repos"}, MatchAny: any,
		}, "")
	}
	for _, tr := range []*core.Trigger{
		scoped("alice-app", "alice", map[string][]string{"repository": {"acme/app"}}),
		scoped("bob-other", "bob", map[string][]string{"repository": {"acme/other"}}),
		scoped("carol-empty", "carol", map[string][]string{"repository": {}}),
	} {
		env.route(tr, "100", core.ConnectionStatusActive)
		env.store.grantAccess(tr.UserID, "100", "repo-1", "1")
	}

	ev := issueOpened("delivery-1", "100", "acme/app")
	ev.Resource = "repo-1"
	rec := env.deliver(t, ev)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"alice-app"}, env.intake.triggerIDs(),
		"bob and carol can see the repository but did not scope to it")
}

// linearLike is a provider that declares no AccessRouting, as Linear's
// receiver may: the default is AccessAndConnection. Its access-gated events
// are about a team (ResourceKey) in a workspace (AccountKey), and one person
// may see teams in several workspaces.
type linearLike struct{ p *TestProvider }

func (linearLike) ID() string                                       { return "linear" }
func (l linearLike) Verify(ctx context.Context, req *Request) error { return l.p.Verify(ctx, req) }
func (l linearLike) Parse(ctx context.Context, req *Request) (*Delivery, error) {
	return l.p.Parse(ctx, req)
}

func newLinearEnv(t *testing.T) *eventsEnv {
	t.Helper()
	env := newEventsEnv(t, "https://api.example.com")
	require.NoError(t, env.registry.Register(linearLike{p: env.provider}))
	return env
}

// linearTrigger is an enabled linear trigger of user's, bound to
// connection (none when ""), listening to every issue event.
func linearTrigger(t *testing.T, id, user, connection string) *core.Trigger {
	t.Helper()
	tr := integrationTrigger(t, id, user, core.IntegrationConfig{Events: []string{"issue.*"}}, "")
	if connection != "" {
		tr.ConnectionID = &connection
	}
	return tr
}

// bind records tr's connection as recording account, with status.
func (e *eventsEnv) bind(tr *core.Trigger, account, status string) {
	e.store.routes["linear"] = append(e.store.routes["linear"], &core.IntegrationTriggerRoute{
		Trigger: tr, ConnectionAccount: account, ConnectionStatus: status,
	})
}

func (e *eventsEnv) deliverTo(t *testing.T, provider string, ev TestDelivery) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(ev)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "http://internal:8080/integrations/"+provider+"/events", strings.NewReader(string(body)))
	req.Header.Set(TestSignatureHeader, SignTestDelivery("test-secret", "https://api.example.com/integrations/"+provider+"/events", body))
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func issueInTeam(delivery, workspace, team string) TestDelivery {
	return TestDelivery{ID: delivery, Account: workspace, Resource: team, Type: "issue.created",
		Attributes: map[string]string{"team_id": team}, Data: map[string]any{"title": "x"}}
}

// A Linear event reaches a trigger only when BOTH hold: its owner has a
// fresh grant for the event's team, and the trigger's own active connection
// is to the event's workspace. Every miss writes NO event row (the fake
// intake is where rows would be recorded).
func TestConnectionScopedAccessRouting(t *testing.T) {
	stale := time.Now().Add(-2 * AccessFreshness)
	cases := []struct {
		name  string
		setup func(env *eventsEnv)
		ev    TestDelivery
		want  []string
	}{{
		name: "public team: every member with a fresh grant, on their own connection",
		setup: func(env *eventsEnv) {
			env.bind(linearTrigger(t, "alice", "alice", "conn-alice"), "ws-a", core.ConnectionStatusActive)
			env.bind(linearTrigger(t, "bob", "bob", "conn-bob"), "ws-a", core.ConnectionStatusActive)
			env.store.grantAccess("alice", "ws-a", "team-public", "")
			env.store.grantAccess("bob", "ws-a", "team-public", "")
		},
		ev:   issueInTeam("d1", "ws-a", "team-public"),
		want: []string{"alice", "bob"},
	}, {
		name: "private team: only its member",
		setup: func(env *eventsEnv) {
			env.bind(linearTrigger(t, "member", "member", "conn-m"), "ws-a", core.ConnectionStatusActive)
			env.bind(linearTrigger(t, "outsider", "outsider", "conn-o"), "ws-a", core.ConnectionStatusActive)
			env.store.grantAccess("member", "ws-a", "team-private", "")
			env.store.grantAccess("outsider", "ws-a", "team-public", "")
		},
		ev:   issueInTeam("d2", "ws-a", "team-private"),
		want: []string{"member"},
	}, {
		name: "private team, nobody a member: nothing",
		setup: func(env *eventsEnv) {
			env.bind(linearTrigger(t, "outsider", "outsider", "conn-o"), "ws-a", core.ConnectionStatusActive)
			env.store.grantAccess("outsider", "ws-a", "team-public", "")
		},
		ev: issueInTeam("d3", "ws-a", "team-private"),
	}, {
		name: "one person in two workspaces: B's event never reaches the trigger bound to A",
		setup: func(env *eventsEnv) {
			env.bind(linearTrigger(t, "alice-on-a", "alice", "conn-a"), "ws-a", core.ConnectionStatusActive)
			env.bind(linearTrigger(t, "alice-on-b", "alice", "conn-b"), "ws-b", core.ConnectionStatusActive)
			env.store.grantAccess("alice", "ws-a", "team-a", "")
			env.store.grantAccess("alice", "ws-b", "team-b", "")
		},
		ev:   issueInTeam("d4", "ws-b", "team-b"),
		want: []string{"alice-on-b"},
	}, {
		name: "a grant in B is not enough for a trigger connected only to A",
		setup: func(env *eventsEnv) {
			env.bind(linearTrigger(t, "alice-on-a", "alice", "conn-a"), "ws-a", core.ConnectionStatusActive)
			env.store.grantAccess("alice", "ws-a", "team-a", "")
			env.store.grantAccess("alice", "ws-b", "team-b", "")
		},
		ev: issueInTeam("d5", "ws-b", "team-b"),
	}, {
		name: "stale grant: nothing",
		setup: func(env *eventsEnv) {
			env.bind(linearTrigger(t, "alice", "alice", "conn-a"), "ws-a", core.ConnectionStatusActive)
			env.store.grantAccessAt("alice", "ws-a", "team-a", "", stale)
		},
		ev: issueInTeam("d6", "ws-a", "team-a"),
	}, {
		name: "connection needs reconnecting: nothing",
		setup: func(env *eventsEnv) {
			env.bind(linearTrigger(t, "alice", "alice", "conn-a"), "ws-a", core.ConnectionStatusNeedsReauth)
			env.store.grantAccess("alice", "ws-a", "team-a", "")
		},
		ev: issueInTeam("d7", "ws-a", "team-a"),
	}, {
		name: "connection revoked (gone from the routes): nothing",
		setup: func(env *eventsEnv) {
			// A revoked or deleted connection drops out of
			// ListIntegrationTriggers; access routing still finds the grant.
			tr := linearTrigger(t, "alice", "alice", "conn-a")
			env.store.routes["linear"] = append(env.store.routes["linear"], &core.IntegrationTriggerRoute{Trigger: tr, ConnectionStatus: core.ConnectionStatusRevoked, ConnectionAccount: "ws-a"})
			env.store.grantAccess("alice", "ws-a", "team-a", "")
		},
		ev: issueInTeam("d8", "ws-a", "team-a"),
	}, {
		name: "no connection at all: nothing",
		setup: func(env *eventsEnv) {
			env.bind(linearTrigger(t, "alice", "alice", ""), "", core.ConnectionStatusActive)
			env.store.grantAccess("alice", "ws-a", "team-a", "")
		},
		ev: issueInTeam("d9", "ws-a", "team-a"),
	}, {
		name: "removed from the team since the last refresh: nothing",
		setup: func(env *eventsEnv) {
			env.bind(linearTrigger(t, "alice", "alice", "conn-a"), "ws-a", core.ConnectionStatusActive)
			env.store.grantAccess("alice", "ws-a", "team-a", "")
		},
		ev: func() TestDelivery {
			// The revocation a refresh would apply, in the same delivery.
			ev := issueInTeam("d10", "ws-a", "team-a")
			ev.Revoke = []core.IntegrationAccessRevocation{{AccountKey: "ws-a", ResourceKey: "team-a"}}
			return ev
		}(),
	}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newLinearEnv(t)
			tc.setup(env)
			rec := env.deliverTo(t, "linear", tc.ev)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			if len(tc.want) == 0 {
				assert.Empty(t, env.intake.all(), "no event row on a miss")
				return
			}
			assert.Equal(t, tc.want, env.intake.triggerIDs())
		})
	}
}

// The same events on an AccessOnly provider (GitHub, the test provider)
// still route on the grant alone: a trigger with no connection, or one whose
// connection records another account, hears them.
func TestAccessOnlyProvidersIgnoreTheConnection(t *testing.T) {
	env := newEventsEnv(t, "https://api.example.com")
	none := integrationTrigger(t, "delegated", "alice", core.IntegrationConfig{Events: []string{"issue.*"}}, "")
	other := integrationTrigger(t, "other-account", "bob", core.IntegrationConfig{Events: []string{"issue.*"}}, "")
	conn := "conn-bob"
	other.ConnectionID = &conn
	env.route(none, "", core.ConnectionStatusActive)
	env.route(other, "elsewhere", core.ConnectionStatusActive)
	env.store.grantAccess("alice", "100", "repo-1", "")
	env.store.grantAccess("bob", "100", "repo-1", "")

	rec := env.deliver(t, issueInTeam("d", "100", "repo-1"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"delegated", "other-account"}, env.intake.triggerIDs())
	for _, a := range env.intake.all() {
		assert.Equal(t, "repo-1", a.Event.Payload["resource"])
	}
}

func TestAccessRoutingDeclarations(t *testing.T) {
	assert.Equal(t, AccessOnly, accessRoutingOf(NewGitHubProvider("s")), "GitHub's routing is unchanged")
	assert.Equal(t, AccessOnly, accessRoutingOf(NewTestProvider("s")))
	assert.Equal(t, AccessAndConnection, accessRoutingOf(linearLike{}), "undeclared is the narrower rule")
	assert.Equal(t, AccessAndConnection, accessRoutingOf(NewSlackProvider("s")))

	assert.Equal(t, AccessRequired, accessRoutingOf(teamRequired{}))

	r := NewRegistry()
	require.NoError(t, r.Register(linearLike{p: NewTestProvider("s")}))
	require.NoError(t, r.Register(teamRequired{linearLike{p: NewTestProvider("s")}}))
	require.NoError(t, r.Register(NewGitHubProvider("s")))
	assert.True(t, r.TriggerConnectionRequired("linear"))
	assert.True(t, r.TriggerConnectionRequired("teams"))
	assert.False(t, r.TriggerConnectionRequired("github"))
	assert.False(t, r.TriggerConnectionRequired("unregistered"))
}

// teamRequired declares AccessRequired: every event it reports must name a
// team. It is what R5's Linear provider is expected to declare.
type teamRequired struct{ linearLike }

func (teamRequired) ID() string                   { return "teams" }
func (teamRequired) AccessRouting() AccessRouting { return AccessRequired }

// An AccessRequired provider's event that names no resource is dropped at
// receipt: it never reaches the triggers connected to its account, which
// the account-keyed path would otherwise route it to.
func TestAccessRequiredDropsEventsWithoutAResource(t *testing.T) {
	env := newEventsEnv(t, "https://api.example.com")
	require.NoError(t, env.registry.Register(teamRequired{linearLike{p: env.provider}}))
	tr := linearTrigger(t, "alice", "alice", "conn-a")
	env.store.routes["teams"] = append(env.store.routes["teams"], &core.IntegrationTriggerRoute{
		Trigger: tr, ConnectionAccount: "ws-a", ConnectionStatus: core.ConnectionStatusActive,
	})
	env.store.grantAccess("alice", "ws-a", "team-a", "")

	noTeam := issueInTeam("d1", "ws-a", "")
	rec := env.deliverTo(t, "teams", noTeam)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Empty(t, env.intake.all(), "no team, no delivery: not even to a connection to the workspace")

	rec = env.deliverTo(t, "teams", issueInTeam("d2", "ws-a", "team-a"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"alice"}, env.intake.triggerIDs())
}
