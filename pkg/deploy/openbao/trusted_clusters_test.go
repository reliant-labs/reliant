package openbao

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"strings"
	"testing"

	jose "github.com/go-jose/go-jose/v4"
)

func jwksOf(t *testing.T, keys ...jose.JSONWebKey) string {
	t.Helper()
	raw, err := json.Marshal(jose.JSONWebKeySet{Keys: keys})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestPEMFromJWKS(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub := func(k any, use string) jose.JSONWebKey { return jose.JSONWebKey{Key: k, Use: use, KeyID: "k"} }

	keys, err := pemFromJWKS(jwksOf(t, pub(&rsaKey.PublicKey, "sig"), pub(&ecKey.PublicKey, ""), pub(&rsaKey.PublicKey, "enc")))
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 2 || !strings.HasPrefix(keys[0], "-----BEGIN PUBLIC KEY-----") {
		t.Errorf("want the two signing keys as PEM, got %d: %v", len(keys), keys)
	}
	for name, tc := range map[string]struct{ in, want string }{
		"a private key":   {jwksOf(t, pub(ecKey, "sig")), "not a public key"},
		"a symmetric key": {jwksOf(t, pub([]byte("0123456789abcdef0123456789abcdef"), "sig")), "not a public key"},
		"no signing key":  {jwksOf(t, pub(&rsaKey.PublicKey, "enc")), "no signing key"},
		"not a key set":   {"nope", "not a JSON Web Key Set"},
	} {
		if _, err := pemFromJWKS(tc.in); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want an error saying %q", name, err, tc.want)
		}
	}
}

// A trusted cluster gets its own mount, one read-only role per namespace on
// exactly its names, and access-admin cannot rewrite that mount either.
func TestBuildAccess_TrustedCluster(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	spec := accessSpec()
	spec.Access.Clusters = append(spec.Access.Clusters, AccessCluster{
		ID: "edge", Audience: "https://openbao/c/edge", BoundIssuer: "https://edge.example",
		JWKS: jwksOf(t, jose.JSONWebKey{Key: &key.PublicKey, Use: "sig"}),
	})
	spec.Access.Bindings = []Binding{{Cluster: "edge", Namespace: "app", Names: []string{"A_NAME"}}}
	doc, err := BuildAccess(spec)
	if err != nil {
		t.Fatal(err)
	}
	var mount *Mount
	for i := range doc.Mounts {
		if doc.Mounts[i].Name == "jwt-edge" {
			mount = &doc.Mounts[i]
		}
	}
	if mount == nil || mount.Trust != "config" || mount.Config["bound_issuer"] != "https://edge.example" || mount.Config["jwt_validation_pubkeys"] == nil {
		t.Fatalf("edge mount = %+v, want the declared keys and issuer", mount)
	}
	var roles []Role
	for _, r := range doc.Roles {
		if r.Mount == "jwt-edge" {
			roles = append(roles, r)
		}
	}
	if len(roles) != 1 || roles[0].Payload["token_type"] != "batch" || roles[0].Payload["token_ttl"] != 600 ||
		roles[0].Payload["bound_subject"] != "system:serviceaccount:app:reliant-secrets" {
		t.Fatalf("edge roles = %+v, want one 10-minute batch role for app's reliant-secrets", roles)
	}
	rules := findPolicy(t, doc, roles[0].Name).Rules
	if len(rules) != 1 || !strings.HasSuffix(rules[0].Path, "/A_NAME") || strings.Join(rules[0].Capabilities, ",") != "read" {
		t.Errorf("edge policy = %+v, want read on A_NAME alone", rules)
	}
	var denied int
	for _, r := range findPolicy(t, doc, PolicyAccessAdmin).Rules {
		if strings.Contains(r.Path, "jwt-edge") && strings.Join(r.Capabilities, ",") == "deny" {
			denied++
		}
	}
	if denied != 3 {
		t.Errorf("access-admin is denied %d of the edge mount's 3 paths", denied)
	}

	bad := spec
	bad.Access.Clusters = append(append([]AccessCluster{}, spec.Access.Clusters[:len(spec.Access.Clusters)-1]...),
		AccessCluster{ID: "edge", Audience: "https://openbao/c/edge", JWKS: spec.Access.Clusters[len(spec.Access.Clusters)-1].JWKS})
	if _, err := BuildAccess(bad); err == nil || !strings.Contains(err.Error(), "no boundIssuer") {
		t.Errorf("jwks without an issuer: %v", err)
	}
}
