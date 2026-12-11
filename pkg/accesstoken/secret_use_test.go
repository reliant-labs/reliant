package accesstoken

import (
	"slices"
	"testing"
	"time"
)

// TestSecretUse_IsItsOwnAuthority pins secret:use (reliant
// dev-docs/proposals/agent-secret-use.md, section 4): it parses, it is
// appended last to AllScopes, and it implies nothing and nothing implies it —
// secret:read and secret:write above all, since whoever may set a secret need
// not be whoever may use it, nor the reverse.
func TestSecretUse_IsItsOwnAuthority(t *testing.T) {
	got, ok := ParseScope("secret:use")
	if !ok || got != ScopeSecretUse {
		t.Fatalf("ParseScope(secret:use) = %q, %v", got, ok)
	}
	if i := slices.Index(AllScopes, ScopeSecretUse); i != len(AllScopes)-1 || AllScopes[i-1] != ScopeMLLedger {
		t.Errorf("secret:use is not appended after ml:ledger: %v", AllScopes)
	}
	if !SetOf(ScopeSecretUse).Permits(ScopeSecretUse) {
		t.Error("secret:use must permit itself")
	}
	for _, other := range AllScopes {
		if other == ScopeSecretUse {
			continue
		}
		if SetOf(other).Permits(ScopeSecretUse) {
			t.Errorf("%s permitted secret:use", other)
		}
		if SetOf(ScopeSecretUse).Permits(other) {
			t.Errorf("secret:use permitted %s", other)
		}
	}
	if SetOf(ScopeSecretRead, ScopeSecretWrite, ScopeReliantAPI, ScopeApprovalsDecide).Permits(ScopeSecretUse) {
		t.Error("the secret scopes, reliant:api and approvals:decide together must not permit secret:use")
	}
	if SetOf(ScopeSecretWrite).Covers(SetOf(ScopeSecretUse)) || SetOf(ScopeSecretUse).Covers(SetOf(ScopeSecretWrite)) {
		t.Error("secret:write and secret:use must not let a holder mint the other")
	}
}

// TestSecretUse_HeldOnlyByAPersonsGrant: sensitive, in no bundle and not
// membership-implied, so nobody holds it until an admin grants it; never on a
// daemon and never elevated to, because it is checked on the person approving
// a use and a token holding it approves nothing.
func TestSecretUse_HeldOnlyByAPersonsGrant(t *testing.T) {
	if c := ClassOf(ScopeSecretUse); c != ClassSensitive {
		t.Errorf("class = %s, want sensitive", c)
	}
	for _, b := range AllBundles {
		if ExpandBundle(b).Has(ScopeSecretUse) {
			t.Errorf("bundle %s carries secret:use: it is held by grant only", b)
		}
	}
	if slices.Contains(ScopesOfClass(ClassMember), ScopeSecretUse) {
		t.Error("secret:use must not be membership-implied")
	}
	if !NeverOnDaemon(ScopeSecretUse) {
		t.Error("secret:use must never ride a daemon's credential: the agent's machine must not hold the authority it asks a person for")
	}
	if Elevatable(ScopeSecretUse) {
		t.Error("secret:use must not be produced by an on-demand exchange")
	}
	if personOnly(ScopeSecretUse) || RegistryOnly(ScopeSecretUse) || IsOAuthClientScope(ScopeSecretUse) {
		t.Error("secret:use is not person-only, registry-only or an OAuth client's whole credential")
	}
	if RequiresActingUser(ScopeSecretUse) {
		t.Error("secret:use acts as no person on a token, like secret:write")
	}
	if f := FederationOf(ScopeSecretUse); f != FederationNone {
		t.Errorf("FederationOf(secret:use) = %v, want none: no CI identity carries it", f)
	}
}

// TestSecretUse_BindsLikeSecretWrite: as a token scope it binds to nothing,
// like secret:write. The per-environment confinement is a consumer's member
// grant checked on the approver, which a token binding would only claim.
func TestSecretUse_BindsLikeSecretWrite(t *testing.T) {
	now := time.Now()
	if err := (Grant{OrgID: "org", Name: "unbound", Scopes: SetOf(ScopeSecretUse)}).Validate(now); err != nil {
		t.Errorf("an unbound secret:use grant was refused: %v", err)
	}
	for _, kind := range []ResourceKind{ResourceEnvironment, ResourcePort, ResourceConnector} {
		for _, s := range []Scope{ScopeSecretWrite, ScopeSecretUse} {
			g := Grant{OrgID: "org", Name: "x", Scopes: SetOf(s), ActingUserID: "u", Resource: &Resource{Kind: kind, ID: "r"}}
			if err := g.Validate(now); err == nil {
				t.Errorf("%s accepted a %s binding", s, kind)
			}
		}
	}
}
