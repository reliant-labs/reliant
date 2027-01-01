package accesstoken

import (
	"testing"
	"time"
)

func TestIsReliantMobile(t *testing.T) {
	now := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	expiry := now.Add(time.Hour)
	past := now.Add(-time.Hour)
	cases := []struct {
		name      string
		change    func(*Principal)
		nil       bool
		want      bool
		grantWant bool
	}{
		{name: "valid", want: true, grantWant: true},
		{name: "nil", nil: true},
		{name: "wildcard", change: func(p *Principal) { p.AllScopes = true }, grantWant: true},
		{name: "mixed scopes", change: func(p *Principal) { p.Scopes = SetOf(ScopeReliantMobileRead, ScopeReliantAPI) }},
		{name: "missing scope", change: func(p *Principal) { p.Scopes = nil }},
		{name: "empty scopes", change: func(p *Principal) { p.Scopes = SetOf() }},
		{name: "wrong scope", change: func(p *Principal) { p.Scopes = SetOf(ScopeReliantAPI) }},
		{name: "wrong client", change: func(p *Principal) { p.ClientID = "other" }},
		{name: "missing client", change: func(p *Principal) { p.ClientID = "" }},
		{name: "audience", change: func(p *Principal) { p.Audience = "https://example.org" }},
		{name: "resource", change: func(p *Principal) { p.Resource = &Resource{Kind: ResourceDaemon, ID: "d"} }},
		{name: "ephemeral", change: func(p *Principal) { p.Ephemeral = true }},
		{name: "missing org", change: func(p *Principal) { p.OrgID = "" }},
		{name: "blank org", change: func(p *Principal) { p.OrgID = " \t" }},
		{name: "missing user", change: func(p *Principal) { p.ActingUserID = "" }},
		{name: "blank user", change: func(p *Principal) { p.ActingUserID = " \t" }},
		{name: "missing expiry", change: func(p *Principal) { p.ExpiresAt = nil }},
		// Shape classification does not establish liveness: the authority checks
		// expiry during introspection. Grant validation rejects nonfuture expiry.
		{name: "expired", change: func(p *Principal) { p.ExpiresAt = &past }, want: true},
		{name: "expires now", change: func(p *Principal) { p.ExpiresAt = &now }, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := &Principal{OrgID: "org", ActingUserID: "user", Scopes: SetOf(ScopeReliantMobileRead), ClientID: ReliantMobileClientID, ExpiresAt: &expiry}
			if tc.nil {
				p = nil
			} else if tc.change != nil {
				tc.change(p)
			}
			if got := p.IsReliantMobile(); got != tc.want {
				t.Fatalf("IsReliantMobile() = %v, want %v", got, tc.want)
			}
			if p == nil {
				return
			}
			// Grant has no wildcard flag; the principal must reject that shape
			// independently even when its resolved scopes look like a valid grant.
			g := Grant{OrgID: p.OrgID, Name: "mobile", ActingUserID: p.ActingUserID,
				Scopes: p.Scopes, ClientID: p.ClientID, Audience: p.Audience,
				Resource: p.Resource, Ephemeral: p.Ephemeral, ExpiresAt: p.ExpiresAt}
			if err := g.Validate(now); (err == nil) != tc.grantWant {
				t.Fatalf("Validate() = %v, want valid %v", err, tc.grantWant)
			}
		})
	}
}

func TestMobileGrant(t *testing.T) {
	now := time.Now()
	expiry := now.Add(time.Hour)
	good := Grant{OrgID: "org", Name: "mobile", ActingUserID: "user", Scopes: SetOf(ScopeReliantMobileRead), ClientID: ReliantMobileClientID, ExpiresAt: &expiry}
	cases := map[string]func(*Grant){
		"valid":          func(*Grant) {},
		"missing client": func(g *Grant) { g.ClientID = "" },
		"other client":   func(g *Grant) { g.ClientID = "other" },
		"audience":       func(g *Grant) { g.Audience = "https://example.org" },
		"mixed":          func(g *Grant) { g.Scopes = SetOf(ScopeReliantMobileRead, ScopeReliantAPI) },
		"other scope":    func(g *Grant) { g.Scopes = SetOf(ScopeReliantAPI) },
		"no user":        func(g *Grant) { g.ActingUserID = "" },
		"no org":         func(g *Grant) { g.OrgID = "" },
		"no expiry":      func(g *Grant) { g.ExpiresAt = nil },
		"daemon":         func(g *Grant) { g.Resource = &Resource{Kind: ResourceDaemon, ID: "d"} },
		"ephemeral":      func(g *Grant) { g.Ephemeral = true },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			g := good
			change(&g)
			err := g.Validate(now)
			if (err == nil) != (name == "valid") {
				t.Fatalf("Validate: %v", err)
			}
		})
	}
	if !RequiresActingUser(ScopeReliantMobileRead) || ClassOf(ScopeReliantMobileRead) != ClassPersonal || !NeverOnDaemon(ScopeReliantMobileRead) {
		t.Fatal("mobile scope flags")
	}
	for _, s := range AllScopes {
		if s != ScopeReliantMobileRead && (SetOf(s).Permits(ScopeReliantMobileRead) || SetOf(ScopeReliantMobileRead).Permits(s)) {
			t.Fatalf("unexpected implication with %s", s)
		}
	}
	if (Grant{ActingUserID: "user"}).Admissible().Has(ScopeReliantMobileRead) {
		t.Fatal("wildcard admits mobile")
	}
}
