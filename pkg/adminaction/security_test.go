package adminaction

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/reliant-labs/forge/pkg/auth"
	"github.com/reliant-labs/forge/pkg/authn"
	"github.com/reliant-labs/forge/pkg/svcerr"
)

// The security cases of the admin-actions design (cp#5410, §8, forge F2):
// each is a named test, and on every refusal the handler must not run.

var refundBody = []byte(`{"order_id":"ord_1","amount_cents":500}`)

func TestSecurity_ValidTokenRunsTheHandlerAsTheOperator(t *testing.T) {
	a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{instance: testPod, release: testRelease})
	a.wantOK(a.post(procRefund, refundBody, a.mint(a.claimsFor(procRefund, refundBody)), nil))

	seen := a.lastSeen()
	if seen.operator == nil || seen.operator.Subject != "reliant:user:9b2f" || seen.operator.Email != "ana@acme.test" ||
		seen.operator.Procedure != procRefund || seen.operator.Reason != "customer asked for a refund" || seen.operator.RunID != "run-1" {
		t.Fatalf("operator = %+v", seen.operator)
	}
	if seen.dryRun {
		t.Fatal("IsDryRun is true on a real run")
	}
}

// §8.1: replay.
func TestSecurity_ReplaySamePodRefusedJTIReused(t *testing.T) {
	a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{instance: testPod})
	tok := a.mint(a.claimsFor(procRefund, refundBody))
	a.wantOK(a.post(procRefund, refundBody, tok, nil))
	a.wantRefused(a.post(procRefund, refundBody, tok, nil), http.StatusUnauthorized, RefusalReplay, 1)
}

func TestSecurity_ReplayOtherPodRefusedInstMismatch(t *testing.T) {
	key := newEnvKey(t, "env-1.1.1")
	clock := newClock()
	podA := newApp(t, key, appOpts{instance: testPod, clock: clock})
	podB := newApp(t, key, appOpts{instance: "api-7f9c-b", clock: clock})
	tok := podA.mint(podA.claimsFor(procRefund, refundBody))
	podA.wantOK(podA.post(procRefund, refundBody, tok, nil))
	podB.wantRefused(podB.post(procRefund, refundBody, tok, nil), http.StatusForbidden, RefusalInstance, 0)
}

// §8.2: wrong procedure, and a path to a non-admin rpc.
func TestSecurity_WrongProcedureRefusedProcMismatch(t *testing.T) {
	a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{})
	tok := a.mint(a.claimsFor(procRefund, refundBody))
	a.wantRefused(a.post(procDelete, refundBody, tok, nil), http.StatusForbidden, RefusalProcedure, 0)
}

func TestSecurity_NonAdminPathIs404BeforeDecode(t *testing.T) {
	a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{})
	// A token minted for the very path, and a body that is not even JSON:
	// the guard answers before reading either.
	c := a.claimsFor(procGet, []byte("not json"))
	res := a.post(procGet, []byte("not json"), a.mint(c), nil)
	if res.status != http.StatusNotFound || a.handlerCalls() != 0 {
		t.Fatalf("got HTTP %d (%s), %d handler calls; want 404 and none", res.status, res.body, a.handlerCalls())
	}
}

// §8.3: body tamper, and bodies that cannot be hashed as sent.
func TestSecurity_BodyTamperRefusedReqHashMismatch(t *testing.T) {
	for name, tampered := range map[string]string{
		"byte changed":      `{"order_id":"ord_1","amount_cents":900}`,
		"fields reordered":  `{"amount_cents":500,"order_id":"ord_1"}`,
		"whitespace added":  `{"order_id": "ord_1","amount_cents":500}`,
		"trailing newline":  `{"order_id":"ord_1","amount_cents":500}` + "\n",
		"field added":       `{"order_id":"ord_1","amount_cents":500,"note":"x"}`,
		"empty body":        ``,
		"other order":       `{"order_id":"ord_2","amount_cents":500}`,
		"duplicated member": `{"order_id":"ord_1","order_id":"ord_2","amount_cents":500}`,
	} {
		t.Run(name, func(t *testing.T) {
			a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{})
			tok := a.mint(a.claimsFor(procRefund, refundBody))
			a.wantRefused(a.post(procRefund, []byte(tampered), tok, nil), http.StatusForbidden, RefusalBodyHash, 0)
		})
	}
}

func TestSecurity_CompressedOrNonJSONBodyRefusedBeforeHashing(t *testing.T) {
	for name, headers := range map[string]map[string]string{
		"gzip":                     {"Content-Encoding": "gzip"},
		"connect stream gzip":      {"Connect-Content-Encoding": "gzip"},
		"application/proto":        {"Content-Type": "application/proto"},
		"connect+json (streaming)": {"Content-Type": "application/connect+json"},
		"grpc":                     {"Content-Type": "application/grpc"},
		"latin1 json":              {"Content-Type": "application/json; charset=latin1"},
	} {
		t.Run(name, func(t *testing.T) {
			a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{})
			tok := a.mint(a.claimsFor(procRefund, refundBody))
			res := a.post(procRefund, refundBody, tok, headers)
			if res.reason != RefusalRequest || a.handlerCalls() != 0 {
				t.Fatalf("got HTTP %d reason %q (%s); want reason %q and no handler call", res.status, res.reason, res.body, RefusalRequest)
			}
		})
	}
	t.Run("GET", func(t *testing.T) {
		a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{})
		res, err := http.Get(a.url + procRefund + "?message=e30&encoding=json")
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.Header.Get(svcerr.ReasonHeader) != RefusalRequest || a.handlerCalls() != 0 {
			t.Fatalf("GET: HTTP %d reason %q", res.StatusCode, res.Header.Get(svcerr.ReasonHeader))
		}
	})
	t.Run("over the size limit", func(t *testing.T) {
		a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{})
		big := []byte(`{"order_id":"` + strings.Repeat("x", DefaultMaxBodyBytes) + `"}`)
		tok := a.mint(a.claimsFor(procRefund, big))
		a.wantRefused(a.post(procRefund, big, tok, nil), http.StatusBadRequest, RefusalRequest, 0)
	})
}

// §8.4: lifetime, clocks, keys, typ and alg.
func TestSecurity_ExpiredRefused(t *testing.T) {
	a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{})
	tok := a.mint(a.claimsFor(procRefund, refundBody))
	a.clock.Advance(MaxTTL + DefaultLeeway + time.Second)
	a.wantRefused(a.post(procRefund, refundBody, tok, nil), http.StatusUnauthorized, RefusalExpired, 0)
}

func TestSecurity_LifetimeOver60sRefused(t *testing.T) {
	a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{})
	// Mint refuses it, so forge one with the same key.
	c := a.claimsFor(procRefund, refundBody)
	c.ID = "long-lived"
	c.ExpiresAt = c.IssuedAt.Add(MaxTTL + time.Second)
	if _, err := Mint(context.Background(), a.key.signer, c); err == nil {
		t.Fatal("Mint minted a token living longer than MaxTTL")
	}
	tok := signRaw(t, a.key, map[string]any{"alg": "ES256", "typ": TokenType, "kid": a.key.kid}, c.wire())
	a.wantRefused(a.post(procRefund, refundBody, tok, nil), http.StatusUnauthorized, RefusalLifetime, 0)
}

func TestSecurity_ClockSkewBound(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(c *Claims, now time.Time)
		reason string // "" = accepted
	}{
		{"iat 20s ahead (within skew)", func(c *Claims, now time.Time) { c.IssuedAt = now.Add(20 * time.Second) }, ""},
		{"iat 45s ahead (beyond skew)", func(c *Claims, now time.Time) { c.IssuedAt = now.Add(45 * time.Second) }, RefusalNotYetValid},
		{"nbf 20s ahead (within skew)", func(c *Claims, now time.Time) { c.NotBefore = now.Add(20 * time.Second) }, ""},
		{"nbf 45s ahead (beyond skew)", func(c *Claims, now time.Time) { c.NotBefore = now.Add(45 * time.Second) }, RefusalNotYetValid},
		{"exp 20s ago (within skew)", func(c *Claims, now time.Time) { c.IssuedAt = now.Add(-80 * time.Second) }, ""},
		{"exp 40s ago (beyond skew)", func(c *Claims, now time.Time) { c.IssuedAt = now.Add(-100 * time.Second) }, RefusalExpired},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{})
			c := a.claimsFor(procRefund, refundBody)
			tc.mutate(&c, a.clock.Now())
			res := a.post(procRefund, refundBody, a.mint(c), nil)
			if tc.reason == "" {
				a.wantOK(res)
				return
			}
			a.wantRefused(res, http.StatusUnauthorized, tc.reason, 0)
		})
	}
}

func TestSecurity_OtherEnvKeyRefused(t *testing.T) {
	a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{})
	other := newEnvKey(t, "env-2.1.1")
	tok, err := Mint(context.Background(), other.signer, a.claimsFor(procRefund, refundBody))
	if err != nil {
		t.Fatal(err)
	}
	a.wantRefused(a.post(procRefund, refundBody, tok, nil), http.StatusUnauthorized, RefusalUnknownKey, 0)

	// The other env's key published under THIS env's kid: the signature fails.
	forged, err := NewKeySigner(a.key.kid, other.key)
	if err != nil {
		t.Fatal(err)
	}
	tok, err = Mint(context.Background(), forged, a.claimsFor(procRefund, refundBody))
	if err != nil {
		t.Fatal(err)
	}
	a.wantRefused(a.post(procRefund, refundBody, tok, nil), http.StatusUnauthorized, RefusalSignature, 0)
}

func TestSecurity_OtherEnvAudienceRefused(t *testing.T) {
	a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{})
	c := a.claimsFor(procRefund, refundBody)
	c.Audience = AudienceFor("env-2")
	a.wantRefused(a.post(procRefund, refundBody, a.mint(c), nil), http.StatusUnauthorized, RefusalAudience, 0)

	// Two audiences (this env among them) are refused too: aud is one string.
	w := a.claimsFor(procRefund, refundBody)
	w.ID = "two-auds"
	w.ExpiresAt = w.IssuedAt.Add(MaxTTL)
	payload := map[string]any{}
	raw, _ := json.Marshal(w.wire())
	_ = json.Unmarshal(raw, &payload)
	payload["aud"] = []string{AudienceFor(testEnv), AudienceFor("env-2")}
	tok := signRaw(t, a.key, map[string]any{"alg": "ES256", "typ": TokenType, "kid": a.key.kid}, payload)
	a.wantRefused(a.post(procRefund, refundBody, tok, nil), http.StatusUnauthorized, RefusalMalformed, 0)
}

func TestSecurity_OtherIssuerRefused(t *testing.T) {
	a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{})
	c := a.claimsFor(procRefund, refundBody)
	c.Issuer = "https://evil.test/admin-actions"
	a.wantRefused(a.post(procRefund, refundBody, a.mint(c), nil), http.StatusUnauthorized, RefusalIssuer, 0)
}

func TestSecurity_TypMissingOrJWTRefused(t *testing.T) {
	for name, typ := range map[string]any{"missing": nil, "JWT": "JWT", "at+jwt": "at+jwt"} {
		t.Run(name, func(t *testing.T) {
			a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{})
			c := a.claimsFor(procRefund, refundBody)
			c.ID, c.ExpiresAt = "typ-"+name, c.IssuedAt.Add(MaxTTL)
			h := map[string]any{"alg": "ES256", "kid": a.key.kid}
			if typ != nil {
				h["typ"] = typ
			}
			a.wantRefused(a.post(procRefund, refundBody, signRaw(t, a.key, h, c.wire()), nil), http.StatusUnauthorized, RefusalType, 0)
		})
	}
}

func TestSecurity_AlgNoneRefused(t *testing.T) {
	a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{})
	c := a.claimsFor(procRefund, refundBody)
	c.ID, c.ExpiresAt = "none", c.IssuedAt.Add(MaxTTL)
	h, _ := json.Marshal(map[string]any{"alg": "none", "typ": TokenType, "kid": a.key.kid})
	p, _ := json.Marshal(c.wire())
	tok := b64(h) + "." + b64(p) + "."
	a.wantRefused(a.post(procRefund, refundBody, tok, nil), http.StatusUnauthorized, RefusalAlgorithm, 0)
}

func TestSecurity_HS256KeyedWithPublicKeyRefused(t *testing.T) {
	a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{})
	c := a.claimsFor(procRefund, refundBody)
	c.ID, c.ExpiresAt = "hs256", c.IssuedAt.Add(MaxTTL)
	// The classic confusion: HMAC keyed with the (public) verification key.
	pub, err := x509.MarshalPKIXPublicKey(&a.key.key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	jwk, _ := NewJWK(a.key.kid, &a.key.key.PublicKey)
	for name, secret := range map[string][]byte{"PKIX": pub, "JWK x": []byte(jwk.X)} {
		t.Run(name, func(t *testing.T) {
			tok := jwt.NewWithClaims(jwt.SigningMethodHS256, jwtMap(c.wire()))
			tok.Header["typ"], tok.Header["kid"] = TokenType, a.key.kid
			s, err := tok.SignedString(secret)
			if err != nil {
				t.Fatal(err)
			}
			a.wantRefused(a.post(procRefund, refundBody, s, nil), http.StatusUnauthorized, RefusalAlgorithm, 0)
		})
	}
}

// §8.5: a user's ID token on the admin listener.
func TestSecurity_UserIDTokenOnAdminListenerRefused(t *testing.T) {
	a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{})
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	idToken := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": "https://idp.acme.test", "aud": "acme-web", "sub": "user-1", "email": "user@acme.test",
		"iat": a.clock.Now().Unix(), "exp": a.clock.Now().Add(time.Hour).Unix(),
	})
	s, err := idToken.SignedString(rsaKey)
	if err != nil {
		t.Fatal(err)
	}
	a.wantRefused(a.post(procRefund, refundBody, s, nil), http.StatusUnauthorized, RefusalType, 0)
	// No token at all.
	a.wantRefused(a.post(procRefund, refundBody, "", nil), http.StatusUnauthorized, RefusalMissingToken, 0)
}

// §8.6: impersonation needs both opt-ins; GetUser on an operator call.
func TestSecurity_ImpersonationWithoutRpcOptInRefused(t *testing.T) {
	a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{impersonation: true})
	c := a.claimsFor(procDelete, refundBody)
	c.Actor, c.Subject = c.Subject, "app-user-42"
	a.wantRefused(a.post(procDelete, refundBody, a.mint(c), nil), http.StatusForbidden, RefusalImpersonation, 0)
}

func TestSecurity_ImpersonationWithoutEnvOptInRefused(t *testing.T) {
	a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{impersonation: false})
	c := a.claimsFor(procRefund, refundBody)
	c.Actor, c.Subject = c.Subject, "app-user-42"
	a.wantRefused(a.post(procRefund, refundBody, a.mint(c), nil), http.StatusForbidden, RefusalImpersonation, 0)
}

func TestSecurity_ImpersonationWithBothOptInsRunsAsTheUser(t *testing.T) {
	a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{impersonation: true})
	c := a.claimsFor(procRefund, refundBody)
	c.Actor, c.Subject = c.Subject, "app-user-42"
	a.wantOK(a.post(procRefund, refundBody, a.mint(c), nil))

	seen := a.lastSeen()
	if seen.userErr != nil || seen.user == nil || seen.user.UserID != "app-user-42" {
		t.Fatalf("GetUser = %+v, %v; want app-user-42", seen.user, seen.userErr)
	}
	if by := seen.user.ImpersonatedBy; by == nil || by.Subject != "reliant:user:9b2f" || by.ImpersonatedUserID != "app-user-42" {
		t.Fatalf("Claims.ImpersonatedBy = %+v; want the operator", by)
	}
	if seen.operator == nil || seen.operator.Subject != "reliant:user:9b2f" {
		t.Fatalf("GetOperator = %+v; want the operator, not the user", seen.operator)
	}
}

func TestSecurity_GetUserOnOperatorCallIsNoUser(t *testing.T) {
	a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{impersonation: true})
	a.wantOK(a.post(procRefund, refundBody, a.mint(a.claimsFor(procRefund, refundBody)), nil))
	seen := a.lastSeen()
	if seen.user != nil || seen.userErr == nil {
		t.Fatalf("GetUser on an operator call = %+v, %v; want no user", seen.user, seen.userErr)
	}
}

// §8.7: stale or absent keys answer Unavailable; the verifier still builds.
func TestSecurity_StaleKeysUnavailable(t *testing.T) {
	key := newEnvKey(t, "env-1.1.1")
	a := newApp(t, key, appOpts{keys: keySet(t, time.Now().Add(-auth.DefaultJWKSSnapshotMaxAge-time.Hour), key)})
	a.wantRefused(a.post(procRefund, refundBody, a.mint(a.claimsFor(procRefund, refundBody)), nil),
		http.StatusServiceUnavailable, RefusalKeysUnavailable, 0)
}

func TestSecurity_AbsentKeysUnavailableAndBootSucceeds(t *testing.T) {
	v, err := NewVerifier(VerifierConfig{
		Keys:     auth.JWKSSnapshot{File: t.TempDir() + "/not-delivered.json"},
		Issuer:   testIssuer,
		Audience: AudienceFor(testEnv),
	})
	if err != nil {
		t.Fatalf("NewVerifier failed on absent keys; it must never fail boot: %v", err)
	}
	if err := v.KeysReady(); err == nil {
		t.Fatal("KeysReady() = nil with no keys delivered")
	}
	key := newEnvKey(t, "env-1.1.1")
	c := (&app{clock: newClock()}).claimsFor(procRefund, refundBody)
	tok, err := Mint(context.Background(), key.signer, c)
	if err != nil {
		t.Fatal(err)
	}
	_, err = v.Verify(context.Background(), tok, Request{Procedure: procRefund, Body: refundBody})
	if r, _ := svcerr.ReasonOf(err); r != RefusalKeysUnavailable || !svcerr.IsUnavailable(err) {
		t.Fatalf("Verify with no keys = %v (reason %q); want Unavailable %s", err, r, RefusalKeysUnavailable)
	}
}

func TestSecurity_ReleaseSkewFailedPrecondition(t *testing.T) {
	a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{release: "rel-2"})
	a.wantRefused(a.post(procRefund, refundBody, a.mint(a.claimsFor(procRefund, refundBody)), nil),
		http.StatusBadRequest, RefusalReleaseSkew, 0)
}

// Dry runs are bound to the token: the header alone cannot turn a real run
// into a dry one, nor a dry run into a real one.
func TestSecurity_DryRunBoundToToken(t *testing.T) {
	a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{})
	dry := map[string]string{DryRunHeader: "1"}

	a.wantRefused(a.post(procRefund, refundBody, a.mint(a.claimsFor(procRefund, refundBody)), dry), http.StatusForbidden, RefusalDryRun, 0)

	c := a.claimsFor(procRefund, refundBody)
	c.DryRun = true
	a.wantRefused(a.post(procRefund, refundBody, a.mint(c), nil), http.StatusForbidden, RefusalDryRun, 0)

	d := a.claimsFor(procDelete, refundBody)
	d.DryRun = true
	a.wantRefused(a.post(procDelete, refundBody, a.mint(d), dry), http.StatusBadRequest, RefusalDryRun, 0)

	ok := a.claimsFor(procRefund, refundBody)
	ok.DryRun = true
	a.wantOK(a.post(procRefund, refundBody, a.mint(ok), dry))
	if !a.lastSeen().dryRun {
		t.Fatal("IsDryRun is false on a dry run")
	}
}

func TestSecurity_RoleOutsideProcedureRolesRefused(t *testing.T) {
	op := &Operator{Subject: "reliant:user:1", Roles: []string{"support"}, Procedure: procRefund}
	cfg := InterceptorConfig{Actions: Procedures{procRefund: {Roles: []string{"billing"}}}}
	_, err := admit(authn.ContextWithOperator(context.Background(), op), cfg, procRefund)
	if r, _ := svcerr.ReasonOf(err); r != RefusalRole {
		t.Fatalf("admit = %v; want %s", err, RefusalRole)
	}
	op.Roles = append(op.Roles, "billing")
	if _, err := admit(authn.ContextWithOperator(context.Background(), op), cfg, procRefund); err != nil {
		t.Fatalf("admit with a matching role = %v", err)
	}
}

// The interceptor refuses any call that did not come through a guard, and
// an operator call that also carries a user's credential.
func TestSecurity_InterceptorRefusesUnguardedAndMixedCalls(t *testing.T) {
	cfg := InterceptorConfig{Actions: testActions}
	if _, err := admit(context.Background(), cfg, procRefund); !svcerr.IsUnauthenticated(err) {
		t.Fatalf("admit without an operator = %v; want Unauthenticated", err)
	}
	ctx := authn.ContextWithOperator(context.Background(), &Operator{Subject: "reliant:user:1", Procedure: procRefund})
	ctx = authn.ContextWithClaims(ctx, &auth.Claims{UserID: "user-1"})
	if _, err := admit(ctx, cfg, procRefund); func() string { r, _ := svcerr.ReasonOf(err); return r }() != RefusalUserCredential {
		t.Fatalf("admit with a user credential too = %v; want %s", err, RefusalUserCredential)
	}
	ctx = authn.ContextWithOperator(context.Background(), &Operator{Subject: "reliant:user:1", Procedure: procGet})
	if _, err := admit(ctx, cfg, procGet); func() string { r, _ := svcerr.ReasonOf(err); return r }() != RefusalNotAdmin {
		t.Fatalf("admit of a non-admin procedure = %v; want %s", err, RefusalNotAdmin)
	}
}

// §8.8 (redaction half): debug_redact and marked fields are cleared in
// operator responses.
func TestSecurity_ResponseRedacted(t *testing.T) {
	a := newApp(t, newEnvKey(t, "env-1.1.1"), appOpts{redact: noteMarked})
	res := a.post(procRefund, refundBody, a.mint(a.claimsFor(procRefund, refundBody)), nil)
	a.wantOK(res)
	for _, leaked := range []string{"ada@acme.test", "4111111111111111", "neighbour"} {
		if strings.Contains(res.body, leaked) {
			t.Fatalf("response leaked %q: %s", leaked, res.body)
		}
	}
	for _, kept := range []string{"ord_1", "1111", "2222"} {
		if !strings.Contains(res.body, kept) {
			t.Fatalf("response lost unredacted %q: %s", kept, res.body)
		}
	}
}

// signRaw signs payload with header as k would, for tokens Mint refuses to
// make.
func signRaw(t *testing.T, k envKey, header map[string]any, payload any) string {
	t.Helper()
	h, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	p, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	input := b64(h) + "." + b64(p)
	der, err := k.signer.Sign(context.Background(), []byte(input))
	if err != nil {
		t.Fatal(err)
	}
	sig, err := joseSignature(der)
	if err != nil {
		t.Fatal(err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func jwtMap(w wireClaims) jwt.MapClaims {
	raw, _ := json.Marshal(w)
	m := jwt.MapClaims{}
	_ = json.Unmarshal(raw, &m)
	return m
}
