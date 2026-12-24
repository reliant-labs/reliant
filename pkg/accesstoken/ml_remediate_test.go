package accesstoken

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestMLRemediateScope_ParseAndIsInTheClosedSet(t *testing.T) {
	got, ok := ParseScope("ml:remediate")
	if !ok || got != ScopeMLRemediate {
		t.Fatalf("ParseScope(ml:remediate) = %q, %v", got, ok)
	}
	if RequiresActingUser(ScopeMLRemediate) || RegistryOnly(ScopeMLRemediate) || IsOAuthClientScope(ScopeMLRemediate) {
		t.Error("ml:remediate acts as a person, is registry-only or is an OAuth client scope")
	}
	// Appended after secret:use, so a store's CHECK, which lists the set in
	// this order, moved no existing member; later scopes follow it.
	if i := slices.Index(AllScopes, ScopeMLRemediate); i < 1 || AllScopes[i-1] != ScopeSecretUse {
		t.Errorf("ml:remediate does not follow secret:use in AllScopes: %v", AllScopes)
	}
}

// The executor's credential is a machine's: in no bundle, never elevated,
// never on a daemon, and no CI identity is ever minted it.
func TestMLRemediateScope_IsAMachineCredential(t *testing.T) {
	if got := ClassOf(ScopeMLRemediate); got != ClassStandard {
		t.Errorf("ClassOf(ml:remediate) = %s, want standard", got)
	}
	for _, b := range AllBundles {
		if ExpandBundle(b).Has(ScopeMLRemediate) {
			t.Errorf("bundle %s holds ml:remediate", b)
		}
	}
	if Elevatable(ScopeMLRemediate) {
		t.Error("ml:remediate is elevatable")
	}
	if !NeverOnDaemon(ScopeMLRemediate) {
		t.Error("ml:remediate may ride a daemon")
	}
	if FederationOf(ScopeMLRemediate) != FederationNone || Federatable(ScopeMLRemediate, true) {
		t.Error("ml:remediate is CI-federatable")
	}
	if slices.Contains(FederatableScopes(true), ScopeMLRemediate) || slices.Contains(FederatableScopes(false), ScopeMLRemediate) {
		t.Error("a CI identity is offered ml:remediate")
	}
	for _, other := range AllScopes {
		if got, want := SetOf(ScopeMLRemediate).Permits(other), other == ScopeMLRemediate; got != want {
			t.Errorf("ml:remediate permits %s = %v, want %v", other, got, want)
		}
		if other != ScopeMLRemediate && SetOf(other).Permits(ScopeMLRemediate) {
			t.Errorf("%s permits ml:remediate", other)
		}
	}
}

// The cluster class holds exactly ml:remediate, and nothing CI-federatable.
func TestClusterFederatableScopes(t *testing.T) {
	if got, want := ClusterFederatableScopes(), []Scope{ScopeMLRemediate}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ClusterFederatableScopes() = %v, want %v", got, want)
	}
	for _, s := range AllScopes {
		if ClusterFederatable(s) && (Federatable(s, true) || Federatable(s, false)) {
			t.Errorf("%s is both cluster- and CI-federatable", s)
		}
	}
	if ClusterFederatable(Scope("ml:nope")) {
		t.Error("an unknown scope is cluster-federatable")
	}
}

// A row claiming the cluster class is refused unless it is a machine
// credential: the guard, not the row, decides.
func TestClusterFederatable_GuardRefusesAWrongRow(t *testing.T) {
	saved := catalog
	t.Cleanup(func() { catalog = saved })
	catalog = slices.Clone(saved)
	for i := range catalog {
		if catalog[i].scope == ScopeTestsWrite || catalog[i].scope == ScopeDeployRead || catalog[i].scope == ScopeApprovalsDecide {
			catalog[i].clusterFederatable = true
		}
	}
	for _, s := range []Scope{ScopeTestsWrite, ScopeDeployRead, ScopeApprovalsDecide} {
		if ClusterFederatable(s) {
			t.Errorf("%s (a bundled, personal or member scope) passed the cluster guard", s)
		}
	}
}

// No wildcard resolves to ml:remediate: a person's (unbound or on their
// daemon), an org automation token's, or an environment-bound one's. Only
// its cluster's exchange mints it (TestMLRemediate_OnlyTheExchangeShapeMints).
func TestMLRemediate_NoWildcardResolvesToIt(t *testing.T) {
	shapes := map[string]Grant{
		"person, unbound":      {ActingUserID: "u1"},
		"person, on a daemon":  {ActingUserID: "u1", Resource: &Resource{Kind: ResourceDaemon, ID: "d1"}},
		"org automation":       {},
		"environment-bound":    {Resource: &Resource{Kind: ResourceEnvironment, ID: "env1"}},
		"automation + cluster": {Cluster: "h100"},
	}
	for name, g := range shapes {
		if g.Admissible().Has(ScopeMLRemediate) {
			t.Errorf("%s: the wildcard resolves to ml:remediate", name)
		}
	}
}

// The exchange's shape (ml:remediate alone, the cluster named, no person, no
// binding, an expiry) mints; every generic mint of the scope is refused, and
// no other token may name a cluster.
func TestMLRemediate_OnlyTheExchangeShapeMints(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	exp := now.Add(time.Hour)
	exchange := Grant{OrgID: "org", Name: "ml-remediator h100", Scopes: SetOf(ScopeMLRemediate), Cluster: "h100", ExpiresAt: &exp}
	if err := exchange.Validate(now); err != nil {
		t.Fatalf("the exchange's grant is refused: %v", err)
	}
	cases := map[string]func(g *Grant){
		"no cluster (a generic org automation mint)": func(g *Grant) { g.Cluster = "" },
		"blank cluster":                func(g *Grant) { g.Cluster = "  " },
		"acts as a person":             func(g *Grant) { g.ActingUserID = "u1" },
		"a person, no cluster":         func(g *Grant) { g.Cluster = ""; g.ActingUserID = "u1" },
		"with another scope":           func(g *Grant) { g.Scopes = SetOf(ScopeMLRemediate, ScopeDeployRead) },
		"bound":                        func(g *Grant) { g.Resource = &Resource{Kind: ResourceEnvironment, ID: "env1"} },
		"ephemeral":                    func(g *Grant) { g.Ephemeral = true; g.Resource = &Resource{Kind: ResourceDaemon, ID: "d1"} },
		"never expires":                func(g *Grant) { g.ExpiresAt = nil },
		"a token holding it grants it": func(g *Grant) { g.Cluster = ""; g.GrantorScopes = SetOf(ScopeMLRemediate) },
	}
	for name, mut := range cases {
		g := exchange
		mut(&g)
		if err := g.Validate(now); !errors.Is(err, ErrInvalidGrant) {
			t.Errorf("%s: Validate = %v, want ErrInvalidGrant", name, err)
		}
	}
	other := Grant{OrgID: "org", Name: "ci", Scopes: SetOf(ScopeDeployRead), Cluster: "h100"}
	if err := other.Validate(now); !errors.Is(err, ErrInvalidGrant) {
		t.Errorf("a deploy:read token naming a cluster: Validate = %v, want ErrInvalidGrant", err)
	}
	if err := (Grant{OrgID: "org", Name: "ci", Scopes: SetOf(ScopeDeployRead)}).Validate(now); err != nil {
		t.Errorf("a plain automation token is refused: %v", err)
	}
}

// A row marked for the cluster class that fails ClusterFederatable's guard is
// still a whole credential: no wildcard resolves to it and no generic mint
// carries it.
func TestMLRemediate_AWrongClusterRowIsMintedByNothingGeneric(t *testing.T) {
	saved := catalog
	t.Cleanup(func() { catalog = saved })
	catalog = slices.Clone(saved)
	for i := range catalog {
		if catalog[i].scope == ScopeTestsWrite {
			catalog[i].clusterFederatable = true
		}
	}
	if (Grant{}).Admissible().Has(ScopeTestsWrite) || (Grant{ActingUserID: "u1"}).Admissible().Has(ScopeTestsWrite) {
		t.Error("a wildcard resolves to a cluster-class row")
	}
	if err := (Grant{OrgID: "org", Name: "ci", Scopes: SetOf(ScopeTestsWrite)}).Validate(time.Time{}); !errors.Is(err, ErrInvalidGrant) {
		t.Errorf("a generic mint of a cluster-class row: Validate = %v, want ErrInvalidGrant", err)
	}
}
