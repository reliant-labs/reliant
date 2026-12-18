package accesstoken

import (
	"errors"
	"slices"
	"testing"
	"time"
)

// Both parse and mint, and are appended last in this order, so a store's
// CHECK, which lists the set in AllScopes order, moves no existing member.
func TestAdminScopes_ParseAndIsInTheClosedSet(t *testing.T) {
	for wire, want := range map[string]Scope{
		"admin:read": ScopeAdminRead, "admin:invoke": ScopeAdminInvoke,
	} {
		got, ok := ParseScope(wire)
		if !ok || got != want {
			t.Fatalf("ParseScope(%s) = %q, %v", wire, got, ok)
		}
		if set, err := NewSet([]string{wire}); err != nil || !set.Has(want) {
			t.Fatalf("NewSet(%s) = %v, %v", wire, set, err)
		}
		if RequiresActingUser(want) || RegistryOnly(want) || IsOAuthClientScope(want) {
			t.Errorf("%s acts as a person, is registry-only or is an OAuth client scope", want)
		}
	}
	i := slices.Index(AllScopes, ScopeAdminRead)
	if i < 1 || AllScopes[i-1] != ScopeEventsRead || i+1 != len(AllScopes)-1 || AllScopes[i+1] != ScopeAdminInvoke {
		t.Errorf("admin scopes are not appended last after events:read: %v", AllScopes)
	}
}

func TestAdminScopes_ClassesAndBundles(t *testing.T) {
	for _, s := range AdminScopes {
		if got := ClassOf(s); got != ClassStandard {
			t.Errorf("ClassOf(%s) = %s, want standard", s, got)
		}
		// Agents and workflows act through their person's credential.
		if NeverOnDaemon(s) || !Elevatable(s) {
			t.Errorf("%s must ride a daemon and be elevatable", s)
		}
		if FederationOf(s) != FederationNone || ClusterFederatable(s) {
			t.Errorf("%s is federatable", s)
		}
	}
	// Developers and admins read; only an admin invokes; CI does neither.
	if got, want := BundlesOf(ScopeAdminRead), []Bundle{BundleDeveloper, BundleAdmin}; !slices.Equal(got, want) {
		t.Errorf("BundlesOf(admin:read) = %v, want %v", got, want)
	}
	if got, want := BundlesOf(ScopeAdminInvoke), []Bundle{BundleAdmin}; !slices.Equal(got, want) {
		t.Errorf("BundlesOf(admin:invoke) = %v, want %v", got, want)
	}
	// Not even through an implication: a developer reads runs and invokes nothing.
	if ExpandBundle(BundleDeveloper).Permits(ScopeAdminInvoke) {
		t.Error("the developer bundle reaches admin:invoke")
	}
}

// invoke implies read at the point of use, read implies nothing, and no other
// scope implies either.
func TestAdminScopes_Permits(t *testing.T) {
	invoke := SetOf(ScopeAdminInvoke)
	if !invoke.Permits(ScopeAdminRead) {
		t.Error("admin:invoke does not permit admin:read")
	}
	if invoke.Has(ScopeAdminRead) {
		t.Error("admin:invoke's stored grant was widened")
	}
	for _, s := range AdminScopes {
		for _, other := range AllScopes {
			want := other == s || (s == ScopeAdminInvoke && other == ScopeAdminRead)
			if got := SetOf(s).Permits(other); got != want {
				t.Errorf("%s permits %s = %v, want %v", s, other, got, want)
			}
			if other == s || (other == ScopeAdminInvoke && s == ScopeAdminRead) {
				continue
			}
			if SetOf(other).Permits(s) {
				t.Errorf("%s permits %s", other, s)
			}
		}
	}
	// Covers is exact: implying read at use is not a minting power.
	if SetOf(ScopeTokenWrite, ScopeAdminInvoke).Covers(SetOf(ScopeAdminRead)) {
		t.Error("admin:invoke let a holder mint admin:read")
	}
}

// Either may be granted org-wide or confined to one environment, rides a
// daemon's credential, and binds to nothing else.
func TestAdminScopes_GrantRules(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	env := &Resource{Kind: ResourceEnvironment, ID: "env-prod"}
	for _, s := range AdminScopes {
		for name, g := range map[string]Grant{
			"org-wide":    {OrgID: "org", Name: "support", Scopes: SetOf(s)},
			"env-bound":   {OrgID: "org", Name: "prod support", Scopes: SetOf(s), Resource: env},
			"as a person": {OrgID: "org", Name: "prod support", Scopes: SetOf(s), ActingUserID: "u", Resource: env},
			"on a daemon": {OrgID: "org", Name: "managed", Scopes: SetOf(ScopeDaemonConnect, s), ActingUserID: "u", Resource: &Resource{Kind: ResourceDaemon, ID: "d"}},
		} {
			if err := g.Validate(now); err != nil {
				t.Errorf("%s %s: %v", s, name, err)
			}
		}
		for _, r := range []*Resource{
			{Kind: ResourcePort, ID: PortResourceID("d1", 8080)},
			{Kind: ResourceConnector, ID: "c"},
		} {
			g := Grant{OrgID: "org", Name: "x", Scopes: SetOf(s), ActingUserID: "u", Resource: r}
			if err := g.Validate(now); !errors.Is(err, ErrInvalidGrant) {
				t.Errorf("%s bound to a %s: Validate = %v, want ErrInvalidGrant", s, r.Kind, err)
			}
		}
		p := &Principal{Scopes: SetOf(s), Resource: env}
		if !p.MayReadEnvironment("env-prod") || p.MayReadEnvironment("env-staging") {
			t.Errorf("an env-bound %s token escaped its environment", s)
		}
	}
	daemon := (Grant{ActingUserID: "u", Resource: &Resource{Kind: ResourceDaemon, ID: "d"}}).Admissible()
	if !daemon.Has(ScopeAdminRead) || !daemon.Has(ScopeAdminInvoke) {
		t.Error("a daemon's credential cannot carry the admin scopes: an agent's tool invokes as its person")
	}
}
