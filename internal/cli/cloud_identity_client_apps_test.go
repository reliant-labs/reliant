package cli

import (
	"bytes"
	"strings"
	"testing"
)

// The mobile apps a hosted identity signs in are read back only through
// GetIdentityStatus: the redirects the control plane holds for each, the
// sign-in page it resolved, and a per-app problem. A problem makes the
// identity degraded, so a deploy's wait names the app instead of calling the
// env ready while that app cannot sign in.
func TestIdentityStatus_MobileApps(t *testing.T) {
	doc := identityDoc(`{"hasInstance":true,"state":"IDENTITY_STATE_READY","issuer":"https://x.reliantidentity.com",
		"clientApps":[
			{"name":"acme-mobile","redirects":["com.acme.mobile:/auth/handoff/callback"],"nativeRedirects":["https://links.acme.dev/auth/handoff/callback"]},
			{"name":"acme-kiosk","problem":"app_id gives no redirect scheme"}],
		"clientAppSignInUrl":"https://api.acme.dev/auth/sign-in"}`)

	var out bytes.Buffer
	writeIdentityStatus(&out, doc, "env_1")
	for _, want := range []string{
		"Mobile app: acme-mobile (redirects com.acme.mobile:/auth/handoff/callback; universal links https://links.acme.dev/auth/handoff/callback)",
		"Mobile app: acme-kiosk (PROBLEM: app_id gives no redirect scheme)",
		"Mobile sign-in page: https://api.acme.dev/auth/sign-in",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, out.String())
		}
	}

	r := classifyIdentity(doc)
	if r == nil || r.State != identityDegraded || !strings.Contains(r.Reason, "acme-kiosk") || strings.Contains(r.Reason, "acme-mobile") {
		t.Errorf("a refused app must degrade the identity naming only it: %+v", r)
	}
	if !r.blocking() || !r.failing() {
		t.Errorf("a degraded identity holds a deploy's wait: %+v", r)
	}

	healthy := identityDoc(`{"hasInstance":true,"state":"IDENTITY_STATE_READY","clientApps":[{"name":"acme-mobile","redirects":["com.acme.mobile:/auth/handoff/callback"]}]}`)
	if r := classifyIdentity(healthy); r == nil || r.State != identityReady {
		t.Errorf("a recorded app with no problem leaves the identity ready: %+v", r)
	}
	// A control plane that predates the fields reports none, and nothing changes.
	if r := classifyIdentity(identityIsReady); r == nil || r.State != identityReady {
		t.Errorf("no apps reported: %+v", r)
	}
	var plain bytes.Buffer
	writeIdentityStatus(&plain, identityIsReady, "env_1")
	if strings.Contains(plain.String(), "Mobile") {
		t.Errorf("an identity reporting no apps prints none:\n%s", plain.String())
	}
}
