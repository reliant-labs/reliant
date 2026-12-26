package accesstoken

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestMLLedgerScope_ParseAndIsInTheClosedSet(t *testing.T) {
	got, ok := ParseScope("ml:ledger")
	if !ok || got != ScopeMLLedger {
		t.Fatalf("ParseScope(ml:ledger) = %q, %v", got, ok)
	}
	if set, err := NewSet([]string{"ml:ledger"}); err != nil || !set.Has(ScopeMLLedger) {
		t.Fatalf("NewSet(ml:ledger) = %v, %v", set, err)
	}
	if RequiresActingUser(ScopeMLLedger) || RegistryOnly(ScopeMLLedger) || IsOAuthClientScope(ScopeMLLedger) {
		t.Error("ml:ledger acts as a person, is registry-only or is an OAuth client scope")
	}
	// Appended after obs:content:read, so a store's CHECK, which lists the
	// set in this order, moves no existing member. secret:use came after it.
	if i := slices.Index(AllScopes, ScopeMLLedger); i < 1 || AllScopes[i-1] != ScopeObsContentRead {
		t.Errorf("ml:ledger is not appended after obs:content:read: %v", AllScopes)
	}
}

// The workload credential: held by an explicit grant only, never through a
// bundle, an exchange or a CI identity.
func TestMLLedgerScope_Class(t *testing.T) {
	if got := ClassOf(ScopeMLLedger); got != ClassStandard {
		t.Errorf("ClassOf(ml:ledger) = %s, want standard", got)
	}
	for _, b := range AllBundles {
		if ExpandBundle(b).Has(ScopeMLLedger) {
			t.Errorf("bundle %s holds ml:ledger", b)
		}
	}
	if Elevatable(ScopeMLLedger) {
		t.Error("ml:ledger is elevatable: no person needs it on demand")
	}
	if FederationOf(ScopeMLLedger) != FederationNone {
		t.Error("ml:ledger is federatable")
	}
}

func TestMLLedgerScope_Permits(t *testing.T) {
	for _, other := range AllScopes {
		if got, want := SetOf(ScopeMLLedger).Permits(other), other == ScopeMLLedger; got != want {
			t.Errorf("ml:ledger permits %s = %v, want %v", other, got, want)
		}
		if other != ScopeMLLedger && SetOf(other).Permits(ScopeMLLedger) {
			t.Errorf("%s permits ml:ledger", other)
		}
	}
}

// The environment binding is required: unbound, on a daemon, or bound to any
// other kind of resource, the grant is refused, and no wildcard resolves to it.
func TestMLLedgerScope_GrantRules(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	env := &Resource{Kind: ResourceEnvironment, ID: "env-prod"}
	bound := Grant{OrgID: "o", Name: "train-ledger", Scopes: SetOf(ScopeMLLedger), Resource: env}
	if err := bound.Validate(now); err != nil {
		t.Fatalf("an environment-bound ml:ledger grant was refused: %v", err)
	}
	unbound := Grant{OrgID: "o", Name: "train-ledger", Scopes: SetOf(ScopeMLLedger)}
	if err := unbound.Validate(now); !errors.Is(err, ErrInvalidGrant) {
		t.Errorf("an unbound ml:ledger grant: %v, want ErrInvalidGrant", err)
	}
	onDaemon := Grant{OrgID: "o", Name: "d", Scopes: SetOf(ScopeMLLedger), ActingUserID: "u",
		Resource: &Resource{Kind: ResourceDaemon, ID: "d1"}}
	if err := onDaemon.Validate(now); !errors.Is(err, ErrInvalidGrant) {
		t.Errorf("ml:ledger on a daemon credential: %v, want ErrInvalidGrant", err)
	}
	if (Grant{}).Admissible().Has(ScopeMLLedger) {
		t.Error("an org automation wildcard resolves to ml:ledger")
	}
	if (Grant{ActingUserID: "u", Resource: &Resource{Kind: ResourceDaemon, ID: "d1"}}).Admissible().Has(ScopeMLLedger) {
		t.Error("a daemon's wildcard resolves to ml:ledger")
	}
	if !(Grant{Resource: env}).Admissible().Has(ScopeMLLedger) {
		t.Error("an environment-bound wildcard cannot resolve to ml:ledger")
	}

	// The binding is a real confinement.
	p := &Principal{Scopes: SetOf(ScopeMLLedger), Resource: env}
	if !p.MayActOn(ResourceEnvironment, "env-prod") || p.MayActOn(ResourceEnvironment, "env-staging") {
		t.Error("an ml:ledger token escaped its environment binding")
	}
}
