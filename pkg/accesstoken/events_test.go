package accesstoken

import (
	"slices"
	"testing"
	"time"
)

// events:read parses, mints and follows status:publish, so a store's CHECK,
// which lists the set in AllScopes order, moves no existing member.
func TestEventsReadScope_ParseAndIsInTheClosedSet(t *testing.T) {
	got, ok := ParseScope("events:read")
	if !ok || got != ScopeEventsRead {
		t.Fatalf("ParseScope(events:read) = %q, %v", got, ok)
	}
	if _, err := NewSet([]string{"events:read"}); err != nil {
		t.Errorf("NewSet(events:read): %v", err)
	}
	if !slices.Equal(AllScopes[len(AllScopes)-5:], []Scope{ScopeEventsRead, ScopeAdminRead, ScopeAdminInvoke, ScopeReliantMobileRead, ScopeReliantMobileWorkspace}) {
		t.Errorf("events:read and admin scopes are not appended in order: %v", AllScopes)
	}
	if i := slices.Index(AllScopes, ScopeEventsRead); i < 1 || AllScopes[i-1] != ScopeStatusPublish {
		t.Errorf("events:read must follow status:publish, the member before it: %v", AllScopes)
	}
	if RequiresActingUser(ScopeEventsRead) || RegistryOnly(ScopeEventsRead) || IsOAuthClientScope(ScopeEventsRead) {
		t.Error("events:read acts as a person, is registry-only or is an OAuth client scope")
	}
}

// The feed is its own authority: it implies no family's read and no
// family's scope implies it, deploy:write and obs:write included. A store
// grants it explicitly.
func TestEventsReadScope_IsItsOwnAuthority(t *testing.T) {
	for _, other := range AllScopes {
		if got, want := SetOf(ScopeEventsRead).Permits(other), other == ScopeEventsRead; got != want {
			t.Errorf("events:read permits %s = %v, want %v", other, got, want)
		}
		if other != ScopeEventsRead && SetOf(other).Permits(ScopeEventsRead) {
			t.Errorf("%s permits events:read", other)
		}
	}
	families := SetOf(ScopeDeployWrite, ScopeDeployRead, ScopeObsWrite, ScopeObsRead, ScopeTestsRead, ScopeVulnRead, ScopeBillingRead)
	if families.Permits(ScopeEventsRead) || families.Covers(SetOf(ScopeEventsRead)) {
		t.Error("the family read scopes together must neither permit nor mint events:read")
	}
	if !SetOf(ScopeTokenWrite, ScopeEventsRead).Covers(SetOf(ScopeEventsRead)) {
		t.Error("a holder of events:read cannot grant it")
	}
}

// A standard scope a developer and an admin hold through their bundles, not
// the ci bundle; elevatable, allowed on a daemon, never minted for a CI
// identity.
func TestEventsReadScope_Catalog(t *testing.T) {
	if got := ClassOf(ScopeEventsRead); got != ClassStandard {
		t.Errorf("ClassOf(events:read) = %s, want standard", got)
	}
	if got, want := BundlesOf(ScopeEventsRead), []Bundle{BundleDeveloper, BundleAdmin}; !slices.Equal(got, want) {
		t.Errorf("BundlesOf(events:read) = %v, want %v", got, want)
	}
	if !Elevatable(ScopeEventsRead) {
		t.Error("events:read is not elevatable")
	}
	if NeverOnDaemon(ScopeEventsRead) {
		t.Error("events:read may not ride a daemon")
	}
	if FederationOf(ScopeEventsRead) != FederationNone || ClusterFederatable(ScopeEventsRead) {
		t.Error("events:read is minted for a CI or cluster identity")
	}
}

// events:read binds to one environment or to nothing; bound, it confines the
// token to that env. An org automation token, a daemon's credential and an
// org automation wildcard all carry it.
func TestEventsReadScope_GrantRules(t *testing.T) {
	// A fixed instant: no grant here expires.
	now := time.Date(2026, time.December, 16, 12, 0, 0, 0, time.UTC)
	env := &Resource{Kind: ResourceEnvironment, ID: "env-prod"}
	for name, g := range map[string]Grant{
		"org-wide":    {OrgID: "org", Name: "automation", Scopes: SetOf(ScopeEventsRead)},
		"env-bound":   {OrgID: "org", Name: "prod feed", Scopes: SetOf(ScopeEventsRead), Resource: env},
		"on a daemon": {OrgID: "org", Name: "managed", Scopes: SetOf(ScopeDaemonConnect, ScopeEventsRead), ActingUserID: "u", Resource: &Resource{Kind: ResourceDaemon, ID: "d"}},
		"as a person": {OrgID: "org", Name: "reliant automation", Scopes: SetOf(ScopeEventsRead), ActingUserID: "u"},
	} {
		if err := g.Validate(now); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, kind := range []ResourceKind{ResourcePort, ResourceConnector} {
		g := Grant{OrgID: "org", Name: "x", Scopes: SetOf(ScopeEventsRead), ActingUserID: "u", Resource: &Resource{Kind: kind, ID: "r"}}
		if err := g.Validate(now); err == nil {
			t.Errorf("events:read accepted a %s binding", kind)
		}
	}
	p := &Principal{Scopes: SetOf(ScopeEventsRead), Resource: env}
	if !p.MayReadEnvironment("env-prod") || p.MayReadEnvironment("env-staging") {
		t.Error("an env-bound events:read token escaped its environment")
	}
	if !(Grant{}).Admissible().Has(ScopeEventsRead) {
		t.Error("an org automation wildcard does not hold events:read")
	}
}
