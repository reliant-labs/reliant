package auth

import (
	"context"
	"testing"
	"time"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
)

func TestMobileTokenAuthentication(t *testing.T) {
	expiry := time.Now().Add(time.Hour)
	good := fat.Principal{OrgID: "org", ActingUserID: "user", Scopes: fat.SetOf(fat.ScopeReliantMobileRead), ClientID: fat.ReliantMobileClientID, ExpiresAt: &expiry}
	tests := map[string]func(*fat.Principal){"valid": func(*fat.Principal) {}, "no org": func(p *fat.Principal) { p.OrgID = "" }, "no expiry": func(p *fat.Principal) { p.ExpiresAt = nil }, "wrong client": func(p *fat.Principal) { p.ClientID = "other" }, "mixed": func(p *fat.Principal) { p.Scopes = fat.SetOf(fat.ScopeReliantAPI, fat.ScopeReliantMobileRead) }, "wildcard": func(p *fat.Principal) { p.AllScopes = true }, "daemon": func(p *fat.Principal) { p.Resource = &fat.Resource{Kind: fat.ResourceDaemon, ID: "d"} }}
	tests["expired cached principal"] = func(p *fat.Principal) {
		expired := time.Now().Add(-time.Second)
		p.ExpiresAt = &expired
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			p := good
			change(&p)
			_, _, err := ClaimsForAccessToken(context.Background(), fixedIntrospector{&p}, "rlat_x")
			if (err == nil) != (name == "valid") {
				t.Fatalf("access error %v", err)
			}
			_, _, err = ClaimsForAPIToken(context.Background(), fixedIntrospector{&p}, "rlat_x")
			if err == nil {
				t.Fatal("mobile admitted to unrestricted API")
			}
		})
	}
}
