package openbao

// A second cluster reading the store, against a real OpenBao 2.6.2, both ways
// a cluster's keys can be declared: a static JWKS, and OIDC discovery served
// by an HTTPS issuer the server fetches itself.
//
// Gated by -short (it boots containers).

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	jose "github.com/go-jose/go-jose/v4"
)

func TestSmoke_TrustedClusterAgainstARealOpenBao(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: boots OpenBao and the converge image; runs in task test")
	}
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("docker is not available")
	}
	s := newSmoke(t)

	newKey := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	edgeKey, farKey := newKey(), newKey()
	set := func(k *ecdsa.PrivateKey) string {
		raw, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &k.PublicKey, Use: "sig", Algorithm: "ES256", KeyID: "k"}}})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	// "far" publishes discovery over HTTPS; the server trusts the test server's
	// certificate the way it trusts a public issuer's, through its system roots.
	listener, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	issuer := "https://example.com:" + strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{"issuer": issuer, "jwks_uri": issuer + "/openid/v1/jwks", "id_token_signing_alg_values_supported": []string{"ES256"}})
		case "/openid/v1/jwks":
			_, _ = w.Write([]byte(set(farKey)))
		default:
			http.NotFound(w, r)
		}
	}))
	_ = srv.Listener.Close()
	srv.Listener = listener
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	roots := filepath.Join(s.dir, "issuer-ca.pem")
	mustWrite(t, roots, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})), 0o644)
	// httptest's certificate names example.com; point that name at the host.
	s.serverArgs = []string{"--add-host", "example.com:host-gateway", "-v", roots + ":/issuer-ca.pem:ro", "-e", "SSL_CERT_FILE=/issuer-ca.pem"}

	aud := func(id string) string { return "https://" + s.server + ":8200/c/" + id }
	base := s.spec
	with := base
	with.Access.Clusters = append(append([]AccessCluster{}, base.Access.Clusters...),
		AccessCluster{ID: "edge", Audience: aud("edge"), BoundIssuer: "https://edge.example", JWKS: set(edgeKey)},
		AccessCluster{ID: "far", Audience: aud("far"), BoundIssuer: issuer, OIDCDiscoveryURL: issuer})
	with.Access.Bindings = append(append([]Binding{}, base.Access.Bindings...),
		Binding{Cluster: "edge", Namespace: "app", Names: []string{"EDGE_NAME"}},
		Binding{Cluster: "far", Namespace: "app", Names: []string{"FAR_NAME"}})
	s.setSpec(with)
	s.start()
	s.converge(PhaseConverge, 0)

	writer := s.login("jwt-local", "consumer-control-plane-service", s.audience(), "system:serviceaccount:cp:admin-server", s.rsaKey)
	for _, n := range []string{"A_NAME", "EDGE_NAME", "FAR_NAME"} {
		s.must(writer, http.MethodPut, "secret/data/tenants/demo/prod/"+n, map[string]any{"data": map[string]any{"value": "v-" + n}})
	}

	const sub = "system:serviceaccount:app:reliant-secrets"
	// token signs a service-account token the way that cluster's API server would.
	token := func(key any, iss, audience string) string {
		s.issuer, iss = iss, s.issuer
		defer func() { s.issuer = iss }()
		return s.sign(key, audience, sub)
	}
	role := func(id string) string {
		for _, r := range s.doc().Roles {
			if r.Mount == "jwt-"+id && r.Payload["bound_subject"] == sub {
				return r.Name
			}
		}
		t.Fatalf("no role for %s on jwt-%s", sub, id)
		return ""
	}
	login := func(id, roleName, jwtToken string) (int, string) {
		code, out := s.api("", http.MethodPut, "auth/jwt-"+id+"/login", map[string]any{"role": roleName, "jwt": jwtToken})
		if code != 200 {
			return code, ""
		}
		return code, out["auth"].(map[string]any)["client_token"].(string)
	}
	reads := func(who, tok string, want map[string]int) {
		t.Helper()
		for name, code := range want {
			if got, _ := s.api(tok, http.MethodGet, "secret/data/tenants/demo/prod/"+name, nil); got != code {
				t.Errorf("%s reading %s = %d, want %d", who, name, got, code)
			}
		}
	}
	for _, c := range []struct {
		id, issuer, own string
		key             *ecdsa.PrivateKey
	}{{"edge", "https://edge.example", "EDGE_NAME", edgeKey}, {"far", issuer, "FAR_NAME", farKey}} {
		code, tok := login(c.id, role(c.id), token(c.key, c.issuer, aud(c.id)))
		if code != 200 {
			t.Fatalf("%s: login = %d", c.id, code)
		}
		want := map[string]int{"A_NAME": 403, "EDGE_NAME": 403, "FAR_NAME": 403}
		want[c.own] = 200
		reads(c.id, tok, want)
		if code, _ := s.api(tok, http.MethodPut, "secret/data/tenants/demo/prod/"+c.own, map[string]any{"data": map[string]any{"value": "x"}}); code != 403 {
			t.Errorf("%s wrote a value: %d", c.id, code)
		}
	}
	// The hub's key does not log in on a trusted mount, nor a trusted one on the
	// hub's, nor one trusted cluster's on the other's.
	for what, got := range map[string]struct{ id, jwt string }{
		"the hub's token on jwt-edge":   {"edge", token(s.rsaKey, "https://edge.example", aud("edge"))},
		"edge's token on jwt-far":       {"far", token(edgeKey, issuer, aud("far"))},
		"edge's audience-swapped token": {"edge", token(edgeKey, "https://edge.example", aud("far"))},
	} {
		if code, _ := login(got.id, role(got.id), got.jwt); code == 200 {
			t.Errorf("%s logged in", what)
		}
	}
	if code, _ := login("local", role("local"), token(edgeKey, s.issuer, s.audience())); code == 200 {
		t.Error("edge's token logged in on the hub's mount")
	}

	// Removing the clusters disables their mounts.
	s.setSpec(base)
	s.converge(PhaseConverge, 0)
	for _, id := range []string{"edge", "far"} {
		if code, _ := login(id, "any", token(edgeKey, "https://edge.example", aud(id))); code == 200 || code == 0 {
			t.Errorf("jwt-%s still answers a login: %d", id, code)
		}
	}
	adm := s.login("jwt-local", "consumer-access-admin", s.audience(), "system:serviceaccount:cp:workspace-controller", s.rsaKey)
	if code, out := s.api(adm, http.MethodGet, "sys/auth", nil); code != 200 || out["jwt-edge/"] != nil || out["jwt-far/"] != nil {
		t.Errorf("sys/auth = %d, still lists a removed cluster: %v", code, out)
	}
}
