package cli

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/pkg/release"
)

func TestCloudIdentityStatusSetupSocial(t *testing.T) {
	id := release.ShapeIdentity{Name: release.DefaultIdentityName, Runtime: release.IdentityRuntimeHosted, Social: []release.ShapeIdentitySocial{
		{Type: release.IdentitySocialGitHub, ClientIDSecret: "FIXTURE_GH_ID", ClientSecretSecret: "FIXTURE_GH_SECRET", Scopes: []string{"read:user", "user:email"}},
		{Type: release.IdentitySocialGoogle, ClientID: "fixture-public-id", ClientSecretSecret: "FIXTURE_GOOGLE_SECRET", Scopes: []string{"openid", "email"}},
	}}
	const callback = "https://login.example.test/idps/callback"
	for _, tc := range []struct {
		name, status, want string
		commands           bool
	}{
		{"reported callback", `{"hasInstance":true,"issuer":"https://other.example.test","socialCallbackUrl":"` + callback + `","lastError":"fixture-private-value"}`, "Callback: " + callback, true},
		{"older reader", `{"hasInstance":true,"issuer":"https://login.example.test/"}`, "Callback: " + callback, true},
		{"no instance", `{"hasInstance":false}`, "No usable hosted identity", false},
		{"refused", `{"hasInstance":true,"socialCallbackUrl":"` + callback + `","refused":"fixture-private-value"}`, "No usable hosted identity", false},
		{"shared instance", `{"hasInstance":true,"ownerEnvironmentId":"other-env"}`, "reports a shared instance", false},
		{"bad callback", `{"hasInstance":true,"socialCallbackUrl":"https://login.example.test/idps/callback?code=fixture-private-value"}`, "No usable HTTPS issuer callback", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, calls := socialCheckCP(t, tc.status, 500, `{}`)
			identityTestTargetWithShapes(t, srv.URL, id)
			t.Setenv("IDENTITY_TEST_TOKEN", "fixture-private-value")
			out, err := executeIdentity("status", "prod", "--setup-social")
			if err != nil || !strings.Contains(out, tc.want) || strings.Contains(out, "fixture-private-value") {
				t.Fatalf("setup output = %q, err = %v; want %q and no secret", out, err, tc.want)
			}
			wantCalls := []string{"/" + cloud.ProcGetOrganization, "/controlplane.v1.DeployService/ListEnvironments", "/" + procIdentityStatus}
			if !reflect.DeepEqual(*calls, wantCalls) {
				t.Fatalf("setup requested %v, want status reads only: %v", *calls, wantCalls)
			}
			if !tc.commands {
				if strings.Contains(out, "secret set") || strings.Contains(out, "Callback: ") {
					t.Fatalf("setup should not recommend registration or writes: %s", out)
				}
				return
			}
			for _, want := range []string{
				"Authorization callback URL", "Authorized redirect URIs", "Declared scopes: openid email",
				"secret set --env 'prod' -- 'FIXTURE_GH_ID'", "secret set --env 'prod' -- 'FIXTURE_GH_SECRET'",
				"secret set --env 'prod' -- 'FIXTURE_GOOGLE_SECRET'", "public literal", "does not complete consent or the callback",
			} {
				if !strings.Contains(out, want) {
					t.Errorf("setup did not print %q:\n%s", want, out)
				}
			}
			if strings.Contains(out, "fixture-public-id") {
				t.Fatal("setup printed a value instead of just the store keys")
			}
		})
	}
}

func TestIdentitySocialSetupUnsupportedProviders(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		t.Run(map[bool]string{false: "unsupported only", true: "mixed"}[mixed], func(t *testing.T) {
			id := release.ShapeIdentity{Name: "users", Social: []release.ShapeIdentitySocial{
				{Type: "unsupported", ClientSecretSecret: "UNSUPPORTED_SECRET"},
			}}
			if mixed {
				id.Social = append(id.Social, release.ShapeIdentitySocial{Type: release.IdentitySocialGoogle, ClientSecretSecret: "GOOGLE_SECRET"})
			}
			var out bytes.Buffer
			writeIdentitySocialSetup(&out, "prod", id, testSocialCallback)
			text := out.String()
			if !strings.Contains(text, `Provider "unsupported" is unsupported by this setup guide`) || strings.Contains(text, "UNSUPPORTED_SECRET") {
				t.Fatalf("missing unsupported-provider warning or printed unsupported commands: %s", text)
			}
			for _, guidance := range []string{"An authorized operator", "--check-social", "GOOGLE_SECRET"} {
				if strings.Contains(text, guidance) != mixed {
					t.Errorf("guidance %q present = %v, want %v: %s", guidance, strings.Contains(text, guidance), mixed, text)
				}
			}
		})
	}
}

func TestCloudIdentityStatusSetupSocialRequiresHostedRuntime(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   release.ShapeIdentity
		want string
	}{
		{"unspecified", release.ShapeIdentity{}, "no known hosted runtime"},
		{"host", release.ShapeIdentity{Runtime: release.IdentityRuntimeHost}, "runs on the host"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := tc.id
			id.Name = release.DefaultIdentityName
			id.Social = []release.ShapeIdentitySocial{{Type: release.IdentitySocialGitHub}}
			var out bytes.Buffer
			// No cloud client: non-hosted identities must return before status reads.
			err := showIdentitySocialSetup(context.Background(), &out, nil, nil, "dev", id.Name, []release.ShapeIdentity{id})
			if err != nil || !strings.Contains(out.String(), tc.want) || !strings.Contains(out.String(), "forge env up") {
				t.Fatalf("setup output = %q, err = %v; want %q and local guidance", out.String(), err, tc.want)
			}
			for _, unwanted := range []string{"OAuth setup", "Callback: ", "secret set", "HTTPS"} {
				if strings.Contains(out.String(), unwanted) {
					t.Errorf("non-hosted setup printed %q: %s", unwanted, out.String())
				}
			}
		})
	}
}

func TestCloudIdentityStatusSetupSocialSelectsOneIdentity(t *testing.T) {
	s, srv := newSeveralIdentitiesServer(t, true)
	identityTestTargetWithShapes(t, srv.URL,
		release.ShapeIdentity{Name: "users", Runtime: release.IdentityRuntimeHosted, Social: []release.ShapeIdentitySocial{{Type: release.IdentitySocialGitHub, ClientSecretSecret: "USERS_GH_SECRET"}}},
		release.ShapeIdentity{Name: "operators", Runtime: release.IdentityRuntimeHosted, Social: []release.ShapeIdentitySocial{{Type: release.IdentitySocialGitHub, ClientSecretSecret: "OPERATOR_GH_SECRET"}}},
	)
	t.Setenv("IDENTITY_TEST_TOKEN", "fixture-token")
	if _, err := executeIdentity("status", "prod", "--setup-social"); err == nil || !strings.Contains(err.Error(), "name one with --identity") {
		t.Fatalf("ambiguous setup did not require a selector: %v", err)
	}
	if len(s.sent(procIdentityStatus)) != 0 {
		t.Fatal("ambiguous setup read identity status")
	}
	out, err := executeIdentity("status", "prod", "--setup-social", "--identity", "users")
	if err != nil || !strings.Contains(out, "https://users.example/idps/callback") || !strings.Contains(out, "USERS_GH_SECRET") || strings.Contains(out, "OPERATOR_GH_SECRET") {
		t.Fatalf("expected only the selected identity's guidance: %v\n%s", err, out)
	}
	if sent := s.sent(procIdentityStatus); len(sent) != 1 || sent[0]["identity"] != "users" {
		t.Fatalf("status requests = %v, want only users", sent)
	}
}

func TestCloudIdentityStatusSetupSocialIsOptInTextOnly(t *testing.T) {
	srv, _ := socialCheckCP(t, `{"hasInstance":true,"socialCallbackUrl":"`+testSocialCallback+`"}`, 500, `{}`)
	identityTestTargetWithShapes(t, srv.URL, release.ShapeIdentity{Name: release.DefaultIdentityName, Runtime: release.IdentityRuntimeHosted, Social: []release.ShapeIdentitySocial{{Type: release.IdentitySocialGitHub}}})
	t.Setenv("IDENTITY_TEST_TOKEN", "fixture-token")
	for _, args := range [][]string{nil, {"--json"}} {
		out, err := executeIdentity(append([]string{"status", "prod"}, args...)...)
		if err != nil || !strings.Contains(out, testSocialCallback) || strings.Contains(out, "OAuth setup") || strings.Contains(out, "secret set") {
			t.Fatalf("status %v: %q, %v", args, out, err)
		}
	}
	resolveIdentityCloudTarget = func(context.Context, string, string) (cloud.Endpoint, cloud.Credential, []release.ShapeIdentity, error) {
		t.Fatal("incompatible flags reached target resolution")
		return cloud.Endpoint{}, cloud.Credential{}, nil, nil
	}
	for _, args := range [][]string{{"--json"}, {"--check-social"}, {"--app", "https://app.example.test"}} {
		if _, err := executeIdentity(append([]string{"status", "prod", "--setup-social"}, args...)...); err == nil || !strings.Contains(err.Error(), "read-only text guidance") {
			t.Errorf("setup %v: got %v, want flag refusal", args, err)
		}
	}
}
