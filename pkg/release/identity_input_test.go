package release

import (
	"reflect"
	"strings"
	"testing"
)

func TestIdentityInputSecretName(t *testing.T) {
	for in, want := range map[string]string{
		"GOOGLE_CLIENT_SECRET":                        "RELIANT_IDENTITY_INPUT_GOOGLE_CLIENT_SECRET",
		"RELIANT_IDENTITY_CANARY_GOOGLE_SECRET":       "RELIANT_IDENTITY_INPUT_CANARY_GOOGLE_SECRET",
		"RELIANT_IDENTITY_INPUT_GOOGLE_CLIENT_SECRET": "RELIANT_IDENTITY_INPUT_GOOGLE_CLIENT_SECRET",
		"SMTP_PASSWORD":                               "RELIANT_IDENTITY_INPUT_SMTP_PASSWORD",
	} {
		if got := IdentityInputSecretName(in); got != want {
			t.Errorf("IdentityInputSecretName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestShapeIdentityInputSecrets(t *testing.T) {
	id := ShapeIdentity{
		Social: []ShapeIdentitySocial{
			{Type: IdentitySocialGoogle, ClientID: "1234.apps.example.test", ClientSecretSecret: "G_SECRET"},
			{Type: IdentitySocialGitHub, ClientIDSecret: "GH_ID", ClientSecretSecret: "GH_SECRET"},
		},
		SMTP:      &ShapeIdentitySMTP{Host: "smtp.example.test", Port: 587, Sender: "no-reply@example.test", PasswordSecret: "SMTP_PW"},
		SeedUsers: []ShapeIdentitySeedUser{{Email: "dev@example.test", PasswordSecret: "SEED_PW"}},
	}
	want := []ShapeIdentityInput{
		{Field: "social google client_secret", Name: "G_SECRET"},
		{Field: "social github client_id", Name: "GH_ID"},
		{Field: "social github client_secret", Name: "GH_SECRET"},
		{Field: "smtp password", Name: "SMTP_PW"},
	}
	if got := id.InputSecrets(); !reflect.DeepEqual(got, want) {
		t.Fatalf("InputSecrets() = %+v\nwant %+v (a literal client id and a seed user's password are not inputs)", got, want)
	}
	if got := (ShapeIdentity{}).InputSecrets(); got != nil {
		t.Fatalf("an identity with no social and no smtp has inputs %+v", got)
	}
}

func TestIdentityInputWarnings(t *testing.T) {
	hosted := func(name string, social ...ShapeIdentitySocial) ShapeIdentity {
		return ShapeIdentity{Name: name, Runtime: IdentityRuntimeHosted, Social: social}
	}
	google := func(secret string) ShapeIdentitySocial {
		return ShapeIdentitySocial{Type: IdentitySocialGoogle, ClientID: "1234.apps.example.test", ClientSecretSecret: secret}
	}
	for _, tc := range []struct {
		name string
		ids  []ShapeIdentity
		// want are substrings of the one warning, nil for none.
		want []string
	}{
		{name: "reserved name", ids: []ShapeIdentity{hosted("identity", google("RELIANT_IDENTITY_INPUT_GOOGLE_CLIENT_SECRET"))}},
		{
			name: "legacy name under RELIANT_IDENTITY_",
			ids:  []ShapeIdentity{hosted("identity", google("RELIANT_IDENTITY_CANARY_GOOGLE_SECRET"))},
			want: []string{`identity "identity" social google client_secret RELIANT_IDENTITY_CANARY_GOOGLE_SECRET is read`, "Store it as RELIANT_IDENTITY_INPUT_CANARY_GOOGLE_SECRET"},
		},
		{
			name: "name outside RELIANT_IDENTITY_",
			ids:  []ShapeIdentity{hosted("identity", google("GOOGLE_CLIENT_SECRET"))},
			want: []string{"GOOGLE_CLIENT_SECRET is outside RELIANT_IDENTITY_, the only names Reliant Cloud reads", "only if its secret policy allows it", "Store it as RELIANT_IDENTITY_INPUT_GOOGLE_CLIENT_SECRET"},
		},
		{
			name: "legacy name inside an identity's outputs",
			ids:  []ShapeIdentity{hosted("identity", google("RELIANT_IDENTITY_IDENTITY_GOOGLE_SECRET"))},
			want: []string{`inside identity "identity"'s output names (RELIANT_IDENTITY_IDENTITY_*)`, "Store it as RELIANT_IDENTITY_INPUT_IDENTITY_GOOGLE_SECRET"},
		},
		{
			name: "reserved name inside an identity named input",
			ids:  []ShapeIdentity{hosted("input"), hosted("users", google("RELIANT_IDENTITY_INPUT_GOOGLE_CLIENT_SECRET"))},
			want: []string{`inside identity "input"'s output names (RELIANT_IDENTITY_INPUT_*)`, `Rename identity "input"`},
		},
		{
			name: "a host-run identity takes any name",
			ids:  []ShapeIdentity{{Name: "identity", Runtime: IdentityRuntimeHost, Social: []ShapeIdentitySocial{google("GOOGLE_CLIENT_SECRET")}}},
		},
		{
			name: "a host-run identity named input writes no managed secret",
			ids:  []ShapeIdentity{{Name: "input", Runtime: IdentityRuntimeHost}, hosted("users", google("RELIANT_IDENTITY_INPUT_GOOGLE_CLIENT_SECRET"))},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := IdentityInputWarnings(tc.ids)
			if tc.want == nil {
				if len(got) != 0 {
					t.Fatalf("warnings %q, want none", got)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("warnings %q, want one", got)
			}
			for _, w := range tc.want {
				if !strings.Contains(got[0], w) {
					t.Errorf("warning %q does not name %q", got[0], w)
				}
			}
		})
	}
}

// TestShapeValidateKeepsUnreservedIdentityInputs: a stored shape whose hosted
// identity names an input outside RELIANT_IDENTITY_INPUT_ (or outside
// RELIANT_IDENTITY_ altogether) still validates. Shape.Validate runs on every
// stored bundle a control plane decodes, so refusing these here would make an
// env's recorded release unreadable after a pin bump; the rule is KCL's, at
// render, and a warning here (IdentityInputWarnings).
func TestShapeValidateKeepsUnreservedIdentityInputs(t *testing.T) {
	for _, name := range []string{"GOOGLE_CLIENT_SECRET", "RELIANT_IDENTITY_CANARY_GOOGLE_SECRET"} {
		s := Shape{Identity: &ShapeIdentity{
			Name: DefaultIdentityName, Runtime: IdentityRuntimeHosted, Login: ShapeIdentityLogin{Mode: IdentityLoginNative},
			Social: []ShapeIdentitySocial{{Type: IdentitySocialGoogle, ClientID: "1234.apps.example.test", ClientSecretSecret: name, Scopes: []string{"openid"}}},
		}}
		if err := s.Validate(); err != nil {
			t.Errorf("a stored hosted identity reading %s no longer validates: %v", name, err)
		}
	}
}
