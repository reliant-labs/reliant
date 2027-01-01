package accesstoken

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

func TestConnectionsManage_ParseAndIsInTheClosedSet(t *testing.T) {
	got, ok := ParseScope("connections:manage")
	if !ok || got != ScopeConnectionsManage {
		t.Fatalf("ParseScope(connections:manage) = %q, %v", got, ok)
	}
	if set, err := NewSet([]string{"connections:manage"}); err != nil || !set.Has(ScopeConnectionsManage) {
		t.Fatalf("NewSet(connections:manage) = %v, %v", set, err)
	}
	if !RequiresActingUser(ScopeConnectionsManage) {
		t.Error("connections:manage must act as a person")
	}
	if c := ClassOf(ScopeConnectionsManage); c != ClassPersonal {
		t.Errorf("class = %s, want personal", c)
	}
	if NeverOnDaemon(ScopeConnectionsManage) || Elevatable(ScopeConnectionsManage) || RegistryOnly(ScopeConnectionsManage) {
		t.Error("connections:manage carries a flag questions:answer does not")
	}
	if _, bindable := scopeResourceRules[ScopeConnectionsManage]; bindable {
		t.Error("connections:manage is bindable to a resource")
	}
	if len(ConnectionsScopes) != 1 || !isConnectionsScope(ScopeConnectionsManage) {
		t.Fatalf("ConnectionsScopes = %v", ConnectionsScopes)
	}
	// Appended after sbom:write, so a store's CHECK, which lists the set in
	// this order, moved no existing member; later scopes follow it.
	if i := slices.Index(AllScopes, ScopeConnectionsManage); i < 1 || AllScopes[i-1] != ScopeSBOMWrite {
		t.Errorf("connections:manage does not follow sbom:write in AllScopes: %v", AllScopes)
	}
}

func TestConnectionsManage_PermitsOnlyItselfAndReliantAPIPermitsIt(t *testing.T) {
	api := SetOf(ScopeReliantAPI)
	if !api.Permits(ScopeConnectionsManage) {
		t.Error("reliant:api no longer permits connections:manage")
	}
	if api.Has(ScopeConnectionsManage) {
		t.Error("reliant:api's stored grant was widened")
	}
	held := SetOf(ScopeConnectionsManage)
	for _, other := range AllScopes {
		if got, want := held.Permits(other), other == ScopeConnectionsManage; got != want {
			t.Errorf("connections:manage permits %s = %v, want %v", other, got, want)
		}
		if other == ScopeReliantAPI || other == ScopeConnectionsManage {
			continue
		}
		if SetOf(other).Permits(ScopeConnectionsManage) {
			t.Errorf("%s permitted connections:manage", other)
		}
	}
}

func TestConnectionsManage_GrantRules(t *testing.T) {
	now := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	g := Grant{OrgID: "o", Name: "end-user", Scopes: SetOf(ScopeRunsRead, ScopeApprovalsDecide, ScopeQuestionsAnswer, ScopeConnectionsManage), ActingUserID: "u"}
	if err := g.Validate(now); err != nil {
		t.Fatalf("an end-user session grant was refused: %v", err)
	}
	g.ActingUserID = ""
	if err := g.Validate(now); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("connections:manage without an acting user: %v", err)
	}
	g.ActingUserID = "u"
	g.Resource = &Resource{Kind: ResourceEnvironment, ID: "e"}
	if err := g.Validate(now); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("connections:manage bound to an environment: %v", err)
	}

	// Minting it needs it held: reliant:api permits it at the point of use
	// but does not mint it.
	mint := Grant{OrgID: "o", Name: "x", Scopes: SetOf(ScopeConnectionsManage), ActingUserID: "u", GrantorScopes: SetOf(ScopeReliantAPI)}
	if err := mint.Validate(now); !errors.Is(err, ErrEscalation) {
		t.Errorf("reliant:api minted connections:manage without holding it: %v", err)
	}

	if daemon := (Grant{ActingUserID: "u", Resource: &Resource{Kind: ResourceDaemon, ID: "d"}}).Admissible(); !daemon.Has(ScopeConnectionsManage) {
		t.Error("daemon wildcard lacks connections:manage")
	}
	if (Grant{}).Admissible().Has(ScopeConnectionsManage) {
		t.Error("an org automation wildcard resolved to connections:manage")
	}
}

func TestRequireScope_Connections(t *testing.T) {
	ctxWith := func(scopes ...Scope) context.Context {
		return WithPrincipal(context.Background(), &Principal{ActingUserID: "u", Scopes: SetOf(scopes...)})
	}
	for name, c := range map[string]struct {
		ctx   context.Context
		scope Scope
		ok    bool
	}{
		"manage":                    {ctxWith(ScopeConnectionsManage), ScopeConnectionsManage, true},
		"reliant:api":               {ctxWith(ScopeReliantAPI), ScopeConnectionsManage, true},
		"answer cannot connect":     {ctxWith(ScopeQuestionsAnswer), ScopeConnectionsManage, false},
		"runs:start cannot connect": {ctxWith(ScopeRunsStart), ScopeConnectionsManage, false},
		"manage cannot start runs":  {ctxWith(ScopeConnectionsManage), ScopeRunsStart, false},
	} {
		t.Run(name, func(t *testing.T) {
			err := RequireScope(c.ctx, c.scope)
			if c.ok {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			if !errors.Is(err, svcerr.ErrPermissionDenied) {
				t.Fatalf("err = %v, want permission denied", err)
			}
		})
	}
}
