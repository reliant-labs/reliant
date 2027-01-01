package accesstoken

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestStatusScopes_ParseAndIsInTheClosedSet(t *testing.T) {
	for wire, want := range map[string]Scope{
		"status:write": ScopeStatusWrite, "status:publish": ScopeStatusPublish,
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
	// Appended after ml:remediate, in this order, so a store's CHECK, which
	// lists the set in this order, moves no existing member.
	i := slices.Index(AllScopes, ScopeStatusWrite)
	if i < 1 || AllScopes[i-1] != ScopeMLRemediate || i+1 >= len(AllScopes) || AllScopes[i+1] != ScopeStatusPublish {
		t.Errorf("status scopes are not appended after ml:remediate: %v", AllScopes)
	}
}

func TestStatusScopes_ClassesAndBundles(t *testing.T) {
	for _, s := range StatusScopes {
		if got := ClassOf(s); got != ClassStandard {
			t.Errorf("ClassOf(%s) = %s, want standard", s, got)
		}
	}
	// Developers and admins draft; only an admin publishes; CI does neither.
	for b, want := range map[Bundle][2]bool{
		BundleCI:        {false, false},
		BundleDeveloper: {true, false},
		BundleAdmin:     {true, true},
	} {
		got := ExpandBundle(b)
		if got.Has(ScopeStatusWrite) != want[0] || got.Has(ScopeStatusPublish) != want[1] {
			t.Errorf("%s holds status:write=%v status:publish=%v, want %v", b, got.Has(ScopeStatusWrite), got.Has(ScopeStatusPublish), want)
		}
	}
	// Agents draft; an agent's credential never publishes.
	if NeverOnDaemon(ScopeStatusWrite) || !Elevatable(ScopeStatusWrite) {
		t.Error("status:write must ride a daemon and be elevatable: agents draft")
	}
	if !NeverOnDaemon(ScopeStatusPublish) || Elevatable(ScopeStatusPublish) {
		t.Error("status:publish rides a daemon or is elevatable")
	}
	for _, s := range StatusScopes {
		if FederationOf(s) != FederationNone || ClusterFederatable(s) {
			t.Errorf("%s is federatable", s)
		}
	}
}

// publish implies write at the point of use, write implies nothing, and no
// other scope implies either.
func TestStatusScopes_Permits(t *testing.T) {
	publish := SetOf(ScopeStatusPublish)
	if !publish.Permits(ScopeStatusWrite) {
		t.Error("status:publish does not permit status:write")
	}
	if publish.Has(ScopeStatusWrite) {
		t.Error("status:publish's stored grant was widened")
	}
	for _, s := range StatusScopes {
		for _, other := range AllScopes {
			want := other == s || (s == ScopeStatusPublish && other == ScopeStatusWrite)
			if got := SetOf(s).Permits(other); got != want {
				t.Errorf("%s permits %s = %v, want %v", s, other, got, want)
			}
			if other == s || (other == ScopeStatusPublish && s == ScopeStatusWrite) {
				continue
			}
			if SetOf(other).Permits(s) {
				t.Errorf("%s permits %s", other, s)
			}
		}
	}
	// Covers is exact: implying write at use is not a minting power.
	if SetOf(ScopeTokenWrite, ScopeStatusPublish).Covers(SetOf(ScopeStatusWrite)) {
		t.Error("status:publish let a holder mint status:write")
	}
}

// An org automation token carries either with no acting user, either may be
// confined to one environment, and nothing else binds them.
func TestStatusScopes_GrantRules(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	env := &Resource{Kind: ResourceEnvironment, ID: "env-prod"}
	for _, s := range StatusScopes {
		if err := (Grant{OrgID: "org", Name: "ci", Scopes: SetOf(s)}).Validate(now); err != nil {
			t.Errorf("an org token carrying %s: %v", s, err)
		}
		if err := (Grant{OrgID: "org", Name: "ci", Scopes: SetOf(s), Resource: env}).Validate(now); err != nil {
			t.Errorf("%s bound to an environment was refused: %v", s, err)
		}
		port := &Resource{Kind: ResourcePort, ID: PortResourceID("d1", 8080)}
		if err := (Grant{OrgID: "org", Name: "x", Scopes: SetOf(s), ActingUserID: "u", Resource: port}).Validate(now); !errors.Is(err, ErrInvalidGrant) {
			t.Errorf("%s bound to a port: Validate = %v, want ErrInvalidGrant", s, err)
		}
		p := &Principal{Scopes: SetOf(s), Resource: env}
		if !p.MayReadEnvironment("env-prod") || p.MayReadEnvironment("env-staging") {
			t.Errorf("an env-bound %s token escaped its environment", s)
		}
	}
	daemon := (Grant{ActingUserID: "u", Resource: &Resource{Kind: ResourceDaemon, ID: "d"}}).Admissible()
	if !daemon.Has(ScopeStatusWrite) {
		t.Error("a daemon's credential cannot draft: agents draft status updates")
	}
	// A consumer removes the NeverOnDaemon scopes from a daemon's resolved
	// wildcard, so the agent on it cannot publish.
	if !NeverOnDaemon(ScopeStatusPublish) {
		t.Error("status:publish may ride a daemon's credential")
	}
}
