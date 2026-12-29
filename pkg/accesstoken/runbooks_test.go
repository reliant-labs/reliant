package accesstoken

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestRunbooksScopes_ParseAndIsInTheClosedSet(t *testing.T) {
	for wire, want := range map[string]Scope{
		"runbooks:read": ScopeRunbooksRead, "runbooks:write": ScopeRunbooksWrite, "runbooks:review": ScopeRunbooksReview,
	} {
		got, ok := ParseScope(wire)
		if !ok || got != want {
			t.Fatalf("ParseScope(%s) = %q, %v", wire, got, ok)
		}
		if set, err := NewSet([]string{wire}); err != nil || !set.Has(want) {
			t.Fatalf("NewSet(%s) = %v, %v", wire, set, err)
		}
		if RequiresActingUser(want) || RegistryOnly(want) {
			t.Errorf("%s acts as a person or is registry-only", want)
		}
		if _, bindable := scopeResourceRules[want]; bindable {
			t.Errorf("%s is bindable to a resource: a page spans environments", want)
		}
	}
	// Appended after connections:manage, in this order, so a store's CHECK,
	// which lists the set in this order, moves no existing member.
	i := slices.Index(AllScopes, ScopeRunbooksRead)
	if i < 1 || AllScopes[i-1] != ScopeConnectionsManage ||
		AllScopes[i+1] != ScopeRunbooksWrite || AllScopes[i+2] != ScopeRunbooksReview {
		t.Errorf("runbooks scopes are not appended after connections:manage: %v", AllScopes)
	}
}

func TestRunbooksScopes_Classes(t *testing.T) {
	// Every member reads and writes; a review is held by grant.
	for s, want := range map[Scope]Class{
		ScopeRunbooksRead: ClassMember, ScopeRunbooksWrite: ClassMember, ScopeRunbooksReview: ClassStandard,
	} {
		if got := ClassOf(s); got != want {
			t.Errorf("ClassOf(%s) = %s, want %s", s, got, want)
		}
	}
	for _, b := range []Bundle{BundleDeveloper, BundleAdmin} {
		if got := ExpandBundle(b); !got.Has(ScopeRunbooksRead) || !got.Has(ScopeRunbooksWrite) || !got.Has(ScopeRunbooksReview) {
			t.Errorf("%s lacks a runbooks scope: %s", b, got)
		}
	}
	if got := ExpandBundle(BundleCI); got.Has(ScopeRunbooksRead) || got.Has(ScopeRunbooksWrite) || got.Has(ScopeRunbooksReview) {
		t.Errorf("ci holds a runbooks scope: %s", got)
	}
	// The review never rides an agent's credential.
	if !NeverOnDaemon(ScopeRunbooksReview) || Elevatable(ScopeRunbooksReview) {
		t.Error("runbooks:review rides a daemon or is elevatable")
	}
	if NeverOnDaemon(ScopeRunbooksWrite) || !Elevatable(ScopeRunbooksWrite) {
		t.Error("runbooks:write must ride a daemon: agents write pages")
	}
}

func TestRunbooksScopes_Permits(t *testing.T) {
	write := SetOf(ScopeRunbooksWrite)
	if !write.Permits(ScopeRunbooksRead) {
		t.Error("runbooks:write does not permit runbooks:read")
	}
	if write.Has(ScopeRunbooksRead) {
		t.Error("runbooks:write's stored grant was widened")
	}
	for _, s := range []Scope{ScopeRunbooksRead, ScopeRunbooksWrite, ScopeRunbooksReview} {
		for _, other := range AllScopes {
			want := other == s || (s == ScopeRunbooksWrite && other == ScopeRunbooksRead)
			if got := SetOf(s).Permits(other); got != want {
				t.Errorf("%s permits %s = %v, want %v", s, other, got, want)
			}
			if other == s || (other == ScopeRunbooksWrite && s == ScopeRunbooksRead) {
				continue
			}
			if SetOf(other).Permits(s) {
				t.Errorf("%s permits %s", other, s)
			}
		}
	}
}

func TestRunbooksScopes_GrantRules(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	g := Grant{OrgID: "o", Name: "agent", Scopes: SetOf(ScopeRunbooksRead, ScopeRunbooksWrite), ActingUserID: "u"}
	if err := g.Validate(now); err != nil {
		t.Fatalf("a runbooks grant was refused: %v", err)
	}
	g.Resource = &Resource{Kind: ResourceEnvironment, ID: "e"}
	if err := g.Validate(now); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("runbooks:write bound to an environment: %v", err)
	}
	daemon := (Grant{ActingUserID: "u", Resource: &Resource{Kind: ResourceDaemon, ID: "d"}}).Admissible()
	if !daemon.Has(ScopeRunbooksRead) || !daemon.Has(ScopeRunbooksWrite) {
		t.Error("a daemon's credential cannot read or write runbooks: agents write pages")
	}
	// A consumer removes the NeverOnDaemon scopes from a daemon's resolved
	// wildcard, so the agent on it cannot vouch for its own page.
	if !NeverOnDaemon(ScopeRunbooksReview) {
		t.Error("runbooks:review may ride a daemon's credential")
	}
}
