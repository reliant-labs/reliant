package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

// TestIdentityInputWarningsAtRender: forge env render's notes (and the shape
// projection a deploy passes through) warn for a hosted identity input named
// outside the reserved RELIANT_IDENTITY_INPUT_, naming the reserved name; a
// reserved name and a host-run identity print nothing. A name outside
// RELIANT_IDENTITY_ altogether gets here only on a self-run control plane:
// the render refuses it on Reliant Cloud.
func TestIdentityInputWarningsAtRender(t *testing.T) {
	social := func(secret string) []release.ShapeIdentitySocial {
		return []release.ShapeIdentitySocial{{Type: release.IdentitySocialGoogle, ClientID: "1234.apps.example.test", ClientSecretSecret: secret, Scopes: []string{"openid"}}}
	}
	for _, tc := range []struct {
		name string
		e    *KCLEntities
		want string
	}{
		{"none declared", &KCLEntities{}, ""},
		{"nil entities", nil, ""},
		{"reserved name", &KCLEntities{Identity: &release.ShapeIdentity{Name: "identity", Runtime: release.IdentityRuntimeHosted, Social: social("RELIANT_IDENTITY_INPUT_GOOGLE_CLIENT_SECRET")}}, ""},
		{"host-run", &KCLEntities{Identity: &release.ShapeIdentity{Name: "identity", Runtime: release.IdentityRuntimeHost, Social: social("GOOGLE_CLIENT_SECRET")}}, ""},
		{
			"legacy name",
			&KCLEntities{Identities: []release.ShapeIdentity{{Name: "users", Runtime: release.IdentityRuntimeHosted, Social: social("RELIANT_IDENTITY_CANARY_GOOGLE_SECRET")}}},
			`warning: identity "users" social google client_secret RELIANT_IDENTITY_CANARY_GOOGLE_SECRET is read, but a hosted identity's inputs belong under the reserved RELIANT_IDENTITY_INPUT_. Store it as RELIANT_IDENTITY_INPUT_CANARY_GOOGLE_SECRET`,
		},
		{
			"name outside RELIANT_IDENTITY_, on a self-run control plane",
			&KCLEntities{Identity: &release.ShapeIdentity{Name: "identity", Runtime: release.IdentityRuntimeHosted, Social: social("GOOGLE_CLIENT_SECRET")}},
			`warning: identity "identity" social google client_secret GOOGLE_CLIENT_SECRET is outside RELIANT_IDENTITY_, the only names Reliant Cloud reads`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			writeIdentityInputWarnings(&out, tc.e)
			got := strings.TrimSpace(out.String())
			if tc.want == "" {
				if got != "" {
					t.Fatalf("printed %q, want nothing", got)
				}
				return
			}
			if !strings.HasPrefix(got, tc.want) || strings.Count(got, "\n") != 0 {
				t.Fatalf("printed %q\nwant one line starting %q", got, tc.want)
			}
		})
	}
}

// TestDeclarationRenderNoticesIncludeIdentityInputs: forge env render prints
// the identity input warnings with its other declaration notes.
func TestDeclarationRenderNoticesIncludeIdentityInputs(t *testing.T) {
	var out bytes.Buffer
	writeDeclarationRenderNotices(&out, "prod", &KCLEntities{Identity: &release.ShapeIdentity{
		Name: "identity", Runtime: release.IdentityRuntimeHosted,
		SMTP: &release.ShapeIdentitySMTP{Host: "smtp.example.test", Port: 587, Sender: "no-reply@example.test", PasswordSecret: "RELIANT_IDENTITY_SMTP_PASSWORD"},
	}})
	if !strings.Contains(out.String(), "Store it as RELIANT_IDENTITY_INPUT_SMTP_PASSWORD") {
		t.Fatalf("render notices do not warn for the legacy smtp password name:\n%s", out.String())
	}
}

// TestIdentitySocialSetupNamesTheReservedInput: --setup-social prints the
// `secret set` command for each declared store key, and for a key outside
// RELIANT_IDENTITY_INPUT_ says to rename it first, naming the reserved name.
func TestIdentitySocialSetupNamesTheReservedInput(t *testing.T) {
	id := release.ShapeIdentity{Name: release.DefaultIdentityName, Runtime: release.IdentityRuntimeHosted, Social: []release.ShapeIdentitySocial{
		{Type: release.IdentitySocialGitHub, ClientIDSecret: "RELIANT_IDENTITY_INPUT_GITHUB_CLIENT_ID", ClientSecretSecret: "RELIANT_IDENTITY_CANARY_GITHUB_SECRET", Scopes: []string{"read:user"}},
	}}
	var out bytes.Buffer
	writeIdentitySocialSetup(&out, "prod", id, testSocialCallback)
	text := out.String()
	for _, want := range []string{
		"secret set --env 'prod' -- 'RELIANT_IDENTITY_INPUT_GITHUB_CLIENT_ID'",
		"secret set --env 'prod' -- 'RELIANT_IDENTITY_CANARY_GITHUB_SECRET'",
		"(rename RELIANT_IDENTITY_CANARY_GITHUB_SECRET to RELIANT_IDENTITY_INPUT_CANARY_GITHUB_SECRET in the declaration first",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("setup did not print %q:\n%s", want, text)
		}
	}
	if strings.Count(text, "(rename ") != 1 {
		t.Errorf("setup should note only the key outside the reserved prefix:\n%s", text)
	}
}
