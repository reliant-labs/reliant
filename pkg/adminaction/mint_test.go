package adminaction

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/structpb"
)

func validClaims() Claims {
	return Claims{
		Issuer:        testIssuer,
		Audience:      AudienceFor(testEnv),
		Subject:       "reliant:user:1",
		Procedure:     procRefund,
		RequestSHA256: BodyHash(refundBody),
	}
}

func TestMintRefusesWildcardAndLongLivedTokens(t *testing.T) {
	key := newEnvKey(t, "env-1.1.1")
	cases := map[string]func(c *Claims){
		"no procedure":       func(c *Claims) { c.Procedure = "" },
		"no body hash":       func(c *Claims) { c.RequestSHA256 = "" },
		"no audience":        func(c *Claims) { c.Audience = "" },
		"no issuer":          func(c *Claims) { c.Issuer = "" },
		"no subject":         func(c *Claims) { c.Subject = "" },
		"bare method":        func(c *Claims) { c.Procedure = "/RefundOrder" },
		"no leading slash":   func(c *Claims) { c.Procedure = "shop.v1.OrderService/RefundOrder" },
		"body hash not hash": func(c *Claims) { c.RequestSHA256 = "abc" },
		"ttl over 60s": func(c *Claims) {
			c.IssuedAt = time.Now()
			c.ExpiresAt = c.IssuedAt.Add(MaxTTL + time.Second)
		},
		"expires before issued": func(c *Claims) {
			c.IssuedAt = time.Now()
			c.ExpiresAt = c.IssuedAt.Add(-time.Second)
		},
		"reason too long": func(c *Claims) { c.Reason = strings.Repeat("é", MaxReasonLen+1) },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			c := validClaims()
			mutate(&c)
			if tok, err := Mint(context.Background(), key.signer, c); err == nil {
				t.Fatalf("Mint minted %s", tok)
			}
		})
	}
}

func TestMintDefaultsAndWireForm(t *testing.T) {
	key := newEnvKey(t, "env-1.1.1")
	c := validClaims()
	c.Actor = "reliant:user:op"
	c.Subject = "app-user-1"
	before := time.Now().Truncate(time.Second)
	tok, err := Mint(context.Background(), key.signer, c)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("not a compact JWS: %s", tok)
	}
	var header map[string]string
	decodeSegment(t, parts[0], &header)
	if header["alg"] != "ES256" || header["typ"] != TokenType || header["kid"] != "env-1.1.1" {
		t.Fatalf("header = %v", header)
	}
	var payload map[string]any
	decodeSegment(t, parts[1], &payload)
	if payload["aud"] != AudienceFor(testEnv) {
		t.Fatalf("aud = %#v; want one string", payload["aud"])
	}
	if act, _ := payload["act"].(map[string]any); act["sub"] != "reliant:user:op" {
		t.Fatalf("act = %#v", payload["act"])
	}
	jti, _ := payload["jti"].(string)
	if raw, err := hexLen(jti); err != nil || raw != 16 {
		t.Fatalf("jti %q is not 128 random bits", jti)
	}
	iat, exp := int64(payload["iat"].(float64)), int64(payload["exp"].(float64))
	if iat < before.Unix() || exp-iat != int64(MaxTTL/time.Second) {
		t.Fatalf("iat %d exp %d; want now and now+60", iat, exp)
	}
	if sig, _ := base64.RawURLEncoding.DecodeString(parts[2]); len(sig) != 64 {
		t.Fatalf("signature is %d bytes; ES256 is r‖s, 64", len(sig))
	}

	// Any JOSE library verifies it with the published key.
	parsed, err := jwt.Parse(tok, func(*jwt.Token) (any, error) { return &key.key.PublicKey, nil }, jwt.WithValidMethods([]string{"ES256"}))
	if err != nil || !parsed.Valid {
		t.Fatalf("a standard JOSE library rejects the token: %v", err)
	}
}

// transitSigner stands in for OpenBao transit: it hashes the input itself
// and returns a DER signature.
type transitSigner struct {
	kid string
	key *ecdsa.PrivateKey
	err error
}

func (s transitSigner) KeyID() string { return s.kid }
func (s transitSigner) Sign(_ context.Context, in []byte) ([]byte, error) {
	if s.err != nil {
		return nil, s.err
	}
	return (&keySigner{kid: s.kid, key: s.key}).Sign(context.Background(), in)
}

func TestMintThroughAnExternalSigner(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	jwk, err := NewJWKFromPEM("env-1.1.3", pemKey)
	if err != nil {
		t.Fatal(err)
	}
	ks, _ := KeySet{Issuer: testIssuer, DeliveredAt: time.Now(), Keys: []JWK{jwk}}.Marshal()

	a := newApp(t, envKey{kid: "env-1.1.3", key: key, signer: transitSigner{kid: "env-1.1.3", key: key}}, appOpts{keys: string(ks)})
	a.wantOK(a.post(procRefund, refundBody, a.mint(a.claimsFor(procRefund, refundBody)), nil))

	failing := transitSigner{kid: "env-1.1.3", key: key, err: errors.New("transit sealed")}
	if _, err := Mint(context.Background(), failing, validClaims()); err == nil || !strings.Contains(err.Error(), "transit sealed") {
		t.Fatalf("Mint with a failing signer = %v", err)
	}
}

func TestJoseSignatureRefusesNonDER(t *testing.T) {
	for name, sig := range map[string][]byte{"empty": nil, "raw r||s": make([]byte, 64), "garbage": []byte("xyz")} {
		if _, err := joseSignature(sig); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
}

func TestKeySetRefusesUnusableDocuments(t *testing.T) {
	if _, err := (KeySet{DeliveredAt: time.Now()}).Marshal(); err == nil {
		t.Fatal("a key set with no keys marshalled")
	}
	k := newEnvKey(t, "k")
	j, _ := NewJWK("k", &k.key.PublicKey)
	if _, err := (KeySet{Keys: []JWK{j}}).Marshal(); err == nil {
		t.Fatal("a key set without delivered_at marshalled")
	}
	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if _, err := NewJWK("k", &p384.PublicKey); err == nil {
		t.Fatal("NewJWK accepted a P-384 key")
	}
	if _, err := NewKeySigner("k", p384); err == nil {
		t.Fatal("NewKeySigner accepted a P-384 key")
	}
}

func TestMemoryJTIStoreIsBoundedAndForgetsExpiredIDs(t *testing.T) {
	s := NewMemoryJTIStore(2)
	now := time.Now()
	s.now = func() time.Time { return now }
	ctx := context.Background()
	use := func(jti string, until time.Time) (bool, error) { return s.Use(ctx, jti, until) }

	if fresh, err := use("a", now.Add(time.Minute)); !fresh || err != nil {
		t.Fatalf("first use of a = %v, %v", fresh, err)
	}
	if fresh, err := use("a", now.Add(time.Minute)); fresh || err != nil {
		t.Fatalf("second use of a = %v, %v; want spent", fresh, err)
	}
	if fresh, err := use("b", now.Add(2*time.Minute)); !fresh || err != nil {
		t.Fatalf("use of b = %v, %v", fresh, err)
	}
	if _, err := use("c", now.Add(time.Minute)); !errors.Is(err, ErrJTIStoreFull) {
		t.Fatalf("use past capacity = %v; want ErrJTIStoreFull (never evict a live id)", err)
	}

	now = now.Add(time.Minute + time.Second) // a expired, b live
	if fresh, err := use("c", now.Add(time.Minute)); !fresh || err != nil {
		t.Fatalf("use of c after a expired = %v, %v", fresh, err)
	}
	if fresh, _ := use("b", now.Add(time.Minute)); fresh {
		t.Fatal("b was forgotten before it expired")
	}
	if s.Len() != 2 {
		t.Fatalf("Len = %d; want 2", s.Len())
	}
}

func TestRedactLeavesTheOriginalAndClearsNestedFields(t *testing.T) {
	order := orderDescriptor(t)
	m := newOrder(order, "ord_1")
	c := proto.Clone(m)
	Redact(c, noteMarked)

	f := order.Fields()
	get := func(msg proto.Message, name protoreflect.Name) string {
		return msg.ProtoReflect().Get(f.ByName(name)).String()
	}
	if get(c, "email") != "" || get(c, "note") != "" || get(c, "order_id") != "ord_1" {
		t.Fatalf("redacted copy: email %q note %q id %q", get(c, "email"), get(c, "note"), get(c, "order_id"))
	}
	card := c.ProtoReflect().Get(f.ByName("cards")).List().Get(0).Message()
	if card.Get(card.Descriptor().Fields().ByName("number")).String() != "" {
		t.Fatal("a debug_redact field in a list element survived")
	}
	entry := c.ProtoReflect().Get(f.ByName("by_id")).Map().Get(protoreflectString("c1").MapKey()).Message()
	if entry.Get(entry.Descriptor().Fields().ByName("number")).String() != "" {
		t.Fatal("a debug_redact field in a map value survived")
	}
	if get(m, "email") != "ada@acme.test" {
		t.Fatal("Redact on the clone changed the original")
	}
	Redact(nil, nil)
	Redact((*structpb.Struct)(nil), nil)
}

func protoreflectString(s string) protoreflect.Value { return protoreflect.ValueOfString(s) }

func decodeSegment(t *testing.T, seg string, into any) {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatal(err)
	}
}

func hexLen(s string) (int, error) {
	if len(s)%2 != 0 {
		return 0, errors.New("odd")
	}
	for _, r := range s {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return 0, errors.New("not hex")
		}
	}
	return len(s) / 2, nil
}

func TestProcedureSetIsTheStrictestPolicy(t *testing.T) {
	s := ProcedureSet{procRefund: {}}
	if p, ok := s.Policy(procRefund); !ok || p.Impersonate || p.DryRun || len(p.Roles) != 0 {
		t.Fatalf("Policy(%s) = %+v, %v", procRefund, p, ok)
	}
	if _, ok := s.Policy(procGet); ok {
		t.Fatal("a procedure outside the set is an admin action")
	}
}
