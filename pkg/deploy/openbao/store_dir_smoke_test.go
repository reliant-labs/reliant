package openbao

// The docker smoke for denyStoreDir: a delegated consumer's token carries TWO
// policies, access-admin and the consumer's own grants, and only a real OpenBao
// says which of their rules decides a path.

import (
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"os/exec"
	"testing"
)

func TestSmoke_DelegatedConsumerCannotTouchTheStoresOwnEnv(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: boots OpenBao and the converge image; runs in task test")
	}
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("docker is not available")
	}
	s := newSmoke(t)

	// Two delegated consumers are granted every env. The first holds only
	// what removing a deleted env's secrets takes; the second holds every KV
	// operation, so that each of the denied prefixes has a grant to outrank.
	// A third explicitly reads the store env without exempting either of them.
	every := []Grant{{Path: "secret/metadata/tenants/+/+/", Capabilities: []string{"list"}}}
	for _, op := range []string{"data", "metadata", "detailed-metadata", "subkeys", "delete", "undelete", "destroy"} {
		every = append(every, Grant{Path: "secret/" + op + "/tenants/+/+/*", Capabilities: []string{"create", "read", "update", "patch", "delete", "list"}, WildcardReadReason: "test"})
	}
	spec := s.spec
	spec.Consumers = []Consumer{
		spec.Consumers[0], // writes values, not delegated
		{Name: "access-admin", Workload: "workspace-controller", Namespace: "cp", Delegated: true, Grants: []Grant{
			{Path: "secret/metadata/tenants/+/+/", Capabilities: []string{"list"}},
			{Path: "secret/metadata/tenants/+/+/*", Capabilities: []string{"delete"}},
		}},
		{Name: "every-op", Workload: "every-op", Namespace: "cp", Delegated: true, Grants: every},
		// This exception must not remove either other consumer's data deny.
		{Name: "explicit", Workload: "explicit", Namespace: "cp", Delegated: true, Grants: []Grant{
			{Path: "secret/data/tenants/" + testOrg + "/" + testEnv + "/*", Capabilities: []string{"read"}, WildcardReadReason: "reads the store env explicitly"},
		}},
	}
	s.setSpec(spec)
	s.start()
	s.converge(PhaseConverge, 0)

	writer := s.login("jwt-local", "consumer-control-plane-service", s.audience(), "system:serviceaccount:cp:admin-server", s.rsaKey)
	value := map[string]any{"data": map[string]any{"value": "x"}}
	own, other := testOrg+"/"+testEnv, testOrg+"/other-env"
	for _, path := range []string{own + "/A_NAME", own + "/B_NAME", own + "/sub/NESTED", other + "/A_NAME", other + "/B_NAME"} {
		s.must(writer, http.MethodPost, "secret/data/tenants/"+path, value)
	}

	// The explicit consumer can read this directory, but cannot write it.
	explicit := s.login("jwt-local", "consumer-explicit", s.audience(), "system:serviceaccount:cp:explicit", s.rsaKey)
	s.must(explicit, http.MethodGet, "secret/data/tenants/"+own+"/B_NAME", nil)
	if code, _ := s.api(explicit, http.MethodPost, "secret/data/tenants/"+own+"/B_NAME", value); code != 403 {
		t.Errorf("read-only explicit consumer writes store env: %d, want 403", code)
	}

	// ---- the delegated grant removes another env's secrets, not the store's own
	adm := s.login("jwt-local", "consumer-access-admin", s.audience(), "system:serviceaccount:cp:workspace-controller", s.rsaKey)
	for _, c := range []struct{ method, path string }{
		{"LIST", "secret/metadata/tenants/" + own},
		{"LIST", "secret/metadata/tenants/" + own + "/sub"},
		{http.MethodDelete, "secret/metadata/tenants/" + own + "/A_NAME"},
		{http.MethodDelete, "secret/metadata/tenants/" + own + "/sub/NESTED"},
	} {
		if code, _ := s.api(adm, c.method, c.path, nil); code != 403 {
			t.Errorf("delegated consumer %s %s = %d, want 403", c.method, c.path, code)
		}
	}
	s.must(adm, "LIST", "secret/metadata/tenants/"+other, nil)
	s.must(adm, http.MethodDelete, "secret/metadata/tenants/"+other+"/A_NAME", nil)

	// ---- every KV operation: refused on the store's own env, allowed beside it
	wide := s.login("jwt-local", "consumer-every-op", s.audience(), "system:serviceaccount:cp:every-op", s.rsaKey)
	versions := map[string]any{"versions": []int{1}}
	for _, c := range []struct {
		method, op, name string
		body             map[string]any
	}{
		{http.MethodGet, "data", "B_NAME", nil},
		{http.MethodPost, "data", "B_NAME", value},
		{http.MethodGet, "subkeys", "B_NAME", nil},
		{http.MethodGet, "metadata", "B_NAME", nil},
		{http.MethodPost, "metadata", "B_NAME", map[string]any{"max_versions": 1}},
		{"LIST", "metadata", "", nil},
		{"LIST", "detailed-metadata", "", nil},
		{http.MethodPost, "delete", "B_NAME", versions},
		{http.MethodPost, "undelete", "B_NAME", versions},
		{http.MethodPut, "destroy", "B_NAME", versions},
		{http.MethodDelete, "data", "B_NAME", nil},
		{http.MethodDelete, "metadata", "B_NAME", nil},
	} {
		path := func(env string) string {
			p := "secret/" + c.op + "/tenants/" + env
			if c.name != "" {
				p += "/" + c.name
			}
			return p
		}
		if code, _ := s.api(wide, c.method, path(own), c.body); code != 403 {
			t.Errorf("delegated consumer %s %s = %d, want 403", c.method, path(own), code)
		}
		s.must(wide, c.method, path(other), c.body) // the grant itself works
	}

	// ---- nothing of the store's own env changed, and its readers still read it
	s.expectReads("app", map[string]int{"A_NAME": 200, "B_NAME": 200})

	// ---- the grants a delegated consumer authors are unaffected: a cluster's
	// mount, its config, an env-* policy and a role, on it and on the self mount
	der, err := x509.MarshalPKIXPublicKey(&s.rsaKey.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	publicKey := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	s.must(adm, http.MethodPost, "sys/auth/jwt-tenant", map[string]any{"type": "jwt"})
	s.must(adm, http.MethodPost, "auth/jwt-tenant/config", map[string]any{"jwt_validation_pubkeys": []string{publicKey}, "bound_issuer": s.issuer})
	s.must(adm, http.MethodPut, "sys/policies/acl/env-added", map[string]any{"policy": `path "secret/data/tenants/` + other + `/B_NAME" { capabilities = ["read"] }`})
	s.must(adm, http.MethodGet, "sys/policies/acl/env-added", nil)
	for _, mount := range []string{"jwt-local", "jwt-tenant"} {
		s.must(adm, http.MethodPut, "auth/"+mount+"/role/env-added", map[string]any{
			"role_type": "jwt", "user_claim": "sub", "bound_audiences": []string{s.audience()},
			"bound_subject": "system:serviceaccount:env:reliant-secrets", "token_policies": []string{"env-added"},
		})
		s.must(adm, http.MethodGet, "auth/"+mount+"/role/env-added", nil)
		s.must(adm, http.MethodDelete, "auth/"+mount+"/role/env-added", nil)
	}
	s.must(adm, http.MethodDelete, "sys/policies/acl/env-added", nil)
	s.must(adm, http.MethodDelete, "sys/auth/jwt-tenant", nil)
}
