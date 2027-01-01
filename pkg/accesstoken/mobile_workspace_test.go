package accesstoken

import (
	"testing"
	"time"
)

func TestMobileWorkspaceCredential(t *testing.T) {
	now := time.Now()
	expiry := now.Add(time.Hour)
	past := now.Add(-time.Hour)
	base := Principal{OrgID: "org", ActingUserID: "user", Scopes: SetOf(ScopeReliantMobileWorkspace), ClientID: ReliantMobileClientID, ExpiresAt: &expiry}
	cases := []struct {
		name         string
		change       func(*Principal)
		shape, grant bool
	}{
		{"valid", func(*Principal) {}, true, true},
		{"wildcard", func(p *Principal) { p.AllScopes = true }, false, true},
		{"mixed read", func(p *Principal) { p.Scopes = SetOf(ScopeReliantMobileWorkspace, ScopeReliantMobileRead) }, false, false},
		{"mixed api", func(p *Principal) { p.Scopes = SetOf(ScopeReliantMobileWorkspace, ScopeReliantAPI) }, false, false},
		{"unscoped", func(p *Principal) { p.Scopes = nil }, false, false},
		{"other scope", func(p *Principal) { p.Scopes = SetOf(ScopeReliantAPI) }, false, false},
		{"other client", func(p *Principal) { p.ClientID = "other" }, false, false},
		{"missing client", func(p *Principal) { p.ClientID = "" }, false, false},
		{"audience", func(p *Principal) { p.Audience = "https://example.org" }, false, false},
		{"daemon", func(p *Principal) { p.Resource = &Resource{Kind: ResourceDaemon, ID: "d"} }, false, false},
		{"resource", func(p *Principal) { p.Resource = &Resource{Kind: ResourceEnvironment, ID: "e"} }, false, false},
		{"ephemeral", func(p *Principal) { p.Ephemeral = true }, false, false},
		{"no org", func(p *Principal) { p.OrgID = "  " }, false, false},
		{"no user", func(p *Principal) { p.ActingUserID = "  " }, false, false},
		{"no expiry", func(p *Principal) { p.ExpiresAt = nil }, false, false},
		{"expired", func(p *Principal) { p.ExpiresAt = &past }, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := base
			tc.change(&p)
			if got := p.IsReliantMobileWorkspace(); got != tc.shape {
				t.Fatalf("workspace shape = %v, want %v", got, tc.shape)
			}
			if p.IsReliantMobile() {
				t.Fatal("workspace must not satisfy read predicate")
			}
			if got := p.IsReliantMobileCredential(); got != tc.shape {
				t.Fatalf("mobile credential = %v, want %v", got, tc.shape)
			}
			g := Grant{OrgID: p.OrgID, Name: "mobile", ActingUserID: p.ActingUserID, Scopes: p.Scopes, ClientID: p.ClientID, Audience: p.Audience, Resource: p.Resource, Ephemeral: p.Ephemeral, ExpiresAt: p.ExpiresAt}
			if err := g.Validate(now); (err == nil) != tc.grant {
				t.Fatalf("Validate = %v, want valid %v", err, tc.grant)
			}
		})
	}
	var nilPrincipal *Principal
	if nilPrincipal.IsReliantMobileWorkspace() || nilPrincipal.IsReliantMobileCredential() {
		t.Fatal("nil principal accepted")
	}
	read := base
	read.Scopes = SetOf(ScopeReliantMobileRead)
	if !read.IsReliantMobile() || read.IsReliantMobileWorkspace() || !read.IsReliantMobileCredential() {
		t.Fatal("read predicate semantics changed")
	}
	scope := ScopeReliantMobileWorkspace
	if !RequiresActingUser(scope) || ClassOf(scope) != ClassPersonal || !NeverOnDaemon(scope) {
		t.Fatal("workspace flags")
	}
	for _, other := range AllScopes {
		if other != scope && (SetOf(other).Permits(scope) || SetOf(scope).Permits(other)) {
			t.Fatalf("unexpected implication with %s", other)
		}
	}
	for _, resource := range []*Resource{nil, {Kind: ResourceDaemon, ID: "d"}} {
		if (Grant{ActingUserID: "user", Resource: resource}).Admissible().Has(scope) {
			t.Fatal("wildcard admits workspace")
		}
	}
}
