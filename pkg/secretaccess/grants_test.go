package secretaccess

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// The expected names, policy texts and role bodies below are fixed values. The
// programs that write grants and the programs that log in to them build the
// names independently, so a change here strands live grants.

const (
	pinOrg = "11111111-1111-4111-8111-111111111111"
	pinEnv = "22222222-2222-4222-8222-222222222222"
	pinDir = "secret/data/tenants/" + pinOrg + "/" + pinEnv
)

func pinLayout() Layout {
	return Layout{ReaderMount: "jwt-local", ReaderAudience: "https://secrets.example.com/c/local", ClusterAudienceBase: "https://secrets.example.com/"}
}

func readRule(path string) string {
	return "path \"" + path + "\" {\n  capabilities = [\"read\"]\n}\n"
}

func TestGrantNames_Pinned(t *testing.T) {
	for got, want := range map[string]string{
		ReadGrantName("deployer", pinOrg, pinEnv, ""):               "env-deployer-bd8a503c4b98fad03e150cf26c4da5bf",
		ReadGrantName("telemetry-export", pinOrg, pinEnv, ""):       "env-telemetry-export-3fd3e00586ee80b0185d7aeaa017285d",
		ReadGrantName("workflow-http", pinOrg, pinEnv, "API_TOKEN"): "env-workflow-http-9a04db06fa116c619b925d75af80a47a",
		ReadGrantName("secret-exec", pinOrg, pinEnv, "API_TOKEN"):   "env-secret-exec-8f58c2ee00a09901d1d283f11398a3fe",
		ReadGrantName("client-attest", pinOrg, pinEnv, "API_TOKEN"): "env-client-attest-bc34bb43b7f816e6e1b9755727aa52fe",
		CopyGrantName("move-1"):                                     "env-app-move-968f5fc7456204dcc224af4c0f2797c5",
		DestroyGrantName(pinOrg, pinEnv):                            "env-destroy-c90b08e119e5cf7cac74d75dac33105f",
	} {
		if got != want {
			t.Errorf("name = %s, want %s", got, want)
		}
	}
}

func TestClusterRequest_Mount(t *testing.T) {
	m, err := ClusterRequest{ID: "edge", Issuer: "https://issuer.example.com", PublicKeys: []string{"PEM"}}.Mount()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"bound_issuer": "https://issuer.example.com", "jwt_validation_pubkeys": []string{"PEM"}}
	if m.Name() != "jwt-edge" || !reflect.DeepEqual(m.ConfigPayload(), want) {
		t.Errorf("mount %s config %v", m.Name(), m.ConfigPayload())
	}
	for name, bad := range map[string]ClusterRequest{
		"slash in id":      {ID: "a/b", Issuer: "i", PublicKeys: []string{"k"}},
		"glob in id":       {ID: "a*", Issuer: "i", PublicKeys: []string{"k"}},
		"no issuer":        {ID: "a", PublicKeys: []string{"k"}},
		"no trust":         {ID: "a", Issuer: "i"},
		"both trusts":      {ID: "a", Issuer: "i", OIDCDiscoveryURL: "https://x.example.com", PublicKeys: []string{"k"}},
		"plaintext":        {ID: "a", Issuer: "i", OIDCDiscoveryURL: "http://x.example.com"},
		"loopback":         {ID: "a", Issuer: "i", OIDCDiscoveryURL: "https://127.0.0.1:8200"},
		"metadata address": {ID: "a", Issuer: "i", OIDCDiscoveryURL: "https://169.254.169.254"},
		"metadata name":    {ID: "a", Issuer: "i", OIDCDiscoveryURL: "https://metadata.google.internal."},
		"cluster name":     {ID: "a", Issuer: "i", OIDCDiscoveryURL: "https://kubernetes.default.svc.cluster.local"},
	} {
		if _, err := bad.Mount(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestClusterRequest_DiscoveryBoundary(t *testing.T) {
	for _, host := range []string{"metadata", "metadata.", "kubernetes.default.svc", "openbao.namespace.svc", "openbao.namespace.svc.", "10.0.0.1", "[::1]", "[fe80::1]", "[fe80::1%25eth0]", "[fd00::1]"} {
		r := ClusterRequest{ID: "edge", Issuer: "i", OIDCDiscoveryURL: "https://" + host}
		if _, err := r.MountWithDiscoveryBoundary(func(string) error { return nil }); err == nil {
			t.Errorf("internal host %q accepted", host)
		}
	}
	// These names can look public while DNS, redirects or jwks_uri lead to
	// internal addresses. No discovery URL is safe without the server boundary.
	for _, host := range []string{"issuer.example.com", "127.0.0.1.nip.io", "169.254.169.254.sslip.io"} {
		r := ClusterRequest{ID: "edge", Issuer: "i", OIDCDiscoveryURL: "https://" + host}
		if _, err := r.Mount(); err == nil {
			t.Errorf("%q accepted without an egress boundary", host)
		}
		for _, reason := range []string{"resolved loopback", "resolved link-local", "internal redirect", "internal jwks_uri"} {
			called := false
			_, err := r.MountWithDiscoveryBoundary(func(raw string) error {
				called = true
				if raw != r.OIDCDiscoveryURL {
					t.Errorf("boundary saw %q", raw)
				}
				return errors.New(reason)
			})
			if !called || err == nil || !strings.Contains(err.Error(), reason) {
				t.Errorf("%s: boundary refusal not propagated: %v", reason, err)
			}
		}
	}
	r := ClusterRequest{ID: "edge", Issuer: "i", OIDCDiscoveryURL: "https://issuer.example.com"}
	m, err := r.MountWithDiscoveryBoundary(func(string) error { return nil })
	if err != nil || m.ConfigPayload()["oidc_discovery_url"] != r.OIDCDiscoveryURL {
		t.Fatalf("authorized discovery: %v, %v", m, err)
	}
}

func TestNamespaceReadRequest_Grant(t *testing.T) {
	g, err := NamespaceReadRequest{Org: pinOrg, Env: pinEnv, Cluster: "edge", Namespace: "api", Names: []string{"B_KEY", "A_KEY", "A_KEY"}}.Grant(pinLayout())
	if err != nil {
		t.Fatal(err)
	}
	const name = "env-22222222-edge-51a72909"
	if g.Policy.Name != name || g.RolePath != "auth/jwt-edge/role/"+name {
		t.Errorf("name %s path %s", g.Policy.Name, g.RolePath)
	}
	if want := readRule(pinDir+"/A_KEY") + "\n" + readRule(pinDir+"/B_KEY"); g.Policy.HCL() != want {
		t.Errorf("policy =\n%s", g.Policy.HCL())
	}
	want := map[string]any{
		"role_type":       "jwt",
		"user_claim":      "sub",
		"token_type":      "batch",
		"token_ttl":       600,
		"token_max_ttl":   600,
		"bound_audiences": []string{"https://secrets.example.com/c/edge"},
		"bound_subject":   "system:serviceaccount:api:reliant-secrets",
		"token_policies":  []string{name},
	}
	if !reflect.DeepEqual(g.RoleData, want) {
		t.Errorf("role = %v", g.RoleData)
	}
}

func TestReadRequest_Grant(t *testing.T) {
	const controller = "system:serviceaccount:platform:controller"
	deployer := Reader{Purpose: "deployer", Subject: controller, TokenTTL: "15m", TokenMaxTTL: "1h"}
	g, err := ReadRequest{Org: pinOrg, Env: pinEnv, Names: []string{"B_KEY", "A_KEY"}}.Grant(pinLayout(), deployer)
	if err != nil {
		t.Fatal(err)
	}
	if want := readRule(pinDir+"/A_KEY") + "\n" + readRule(pinDir+"/B_KEY"); g.Policy.HCL() != want {
		t.Errorf("policy =\n%s", g.Policy.HCL())
	}
	want := map[string]any{
		"role_type":       "jwt",
		"user_claim":      "sub",
		"token_ttl":       "15m",
		"token_max_ttl":   "1h",
		"bound_audiences": []string{"https://secrets.example.com/c/local"},
		"bound_subject":   controller,
		"token_policies":  []string{g.Policy.Name},
	}
	if !reflect.DeepEqual(g.RoleData, want) || g.RolePath != "auth/jwt-local/role/"+g.Policy.Name {
		t.Errorf("role %s = %v", g.RolePath, g.RoleData)
	}

	oneName := Reader{Purpose: "workflow-http", Subject: controller, TokenTTL: "60s", MaxNames: 1, Expires: "10m"}
	g, err = ReadRequest{Org: pinOrg, Env: pinEnv, Names: []string{"API_TOKEN"}}.Grant(pinLayout(), oneName)
	if err != nil {
		t.Fatal(err)
	}
	if g.Policy.Name != "env-workflow-http-9a04db06fa116c619b925d75af80a47a" || g.Policy.Payload()["ttl"] != "10m" {
		t.Errorf("policy %s payload %v", g.Policy.Name, g.Policy.Payload())
	}
	if g.RoleData["token_no_default_policy"] != true || g.RoleData["token_max_ttl"] != "60s" {
		t.Errorf("role = %v", g.RoleData)
	}
	if _, err := (ReadRequest{Org: pinOrg, Env: pinEnv, Names: []string{"A", "B"}}).Grant(pinLayout(), oneName); err == nil {
		t.Error("two names for a one-name reader were accepted")
	}
}

func TestReader_Validate(t *testing.T) {
	ok := Reader{Purpose: "deployer", Subject: "system:serviceaccount:a:b", TokenTTL: "15m"}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Reader){
		"reserved copy":    func(r *Reader) { r.Purpose = PurposeCopy },
		"reserved destroy": func(r *Reader) { r.Purpose = PurposeDestroy },
		"purpose form":     func(r *Reader) { r.Purpose = "A/b" },
		"wildcard subject": func(r *Reader) { r.Subject = "system:serviceaccount:a:*" },
		"no ttl":           func(r *Reader) { r.TokenTTL = "" },
		"bad expiry":       func(r *Reader) { r.Expires = "soon" },
	} {
		r := ok
		mutate(&r)
		if r.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestRequests_RefuseAnythingButExactNamesAndPlainSegments(t *testing.T) {
	bad := []string{"*", "A*", "a/b", "../x", "A\" { capabilities = [\"sudo\"] }", "A\nB", "+", "", strings.Repeat("A", MaxNameLen+1)}
	for _, v := range bad {
		if _, err := (NamespaceReadRequest{Org: "o", Env: "e", Cluster: "c", Namespace: "n", Names: []string{v}}).Grant(pinLayout()); err == nil {
			t.Errorf("namespace read accepted name %q", v)
		}
		reader := Reader{Purpose: "deployer", Subject: "system:serviceaccount:a:b", TokenTTL: "15m"}
		if _, err := (ReadRequest{Org: "o", Env: "e", Names: []string{v}}).Grant(pinLayout(), reader); err == nil {
			t.Errorf("read accepted name %q", v)
		}
		if _, err := (ReadRequest{Org: v, Env: "e", Names: []string{"A"}}).Grant(pinLayout(), reader); err == nil && len(v) <= MaxNameLen {
			t.Errorf("read accepted org %q", v)
		}
	}
}

func TestCopyRequest_Grant(t *testing.T) {
	const (
		src2 = "33333333-3333-4333-8333-333333333333"
		dst1 = "55555555-5555-4555-8555-555555555555"
		dst2 = "44444444-4444-4444-8444-444444444444"
	)
	req := CopyRequest{ID: "move-1", FromOrg: "org-a", ToOrg: "org-b", Envs: map[string]string{src2: dst2, pinEnv: dst1}}
	g, err := req.Grant(pinLayout(), "system:serviceaccount:platform:controller", "1h")
	if err != nil {
		t.Fatal(err)
	}
	rule := func(path string, caps ...string) string {
		return "path \"" + path + "\" {\n  capabilities = [\"" + strings.Join(caps, "\", \"") + "\"]\n}\n"
	}
	want := strings.Join([]string{
		rule("secret/data/tenants/org-a/"+pinEnv+"/*", "read"),
		rule("secret/data/tenants/org-a/"+src2+"/*", "read"),
		rule("secret/data/tenants/org-b/"+dst2+"/*", "create", "update"),
		rule("secret/data/tenants/org-b/"+dst1+"/*", "create", "update"),
		rule("secret/metadata/tenants/org-a/"+pinEnv, "list"),
		rule("secret/metadata/tenants/org-a/"+src2, "list"),
		rule("secret/metadata/tenants/org-b/"+dst2, "list"),
		rule("secret/metadata/tenants/org-b/"+dst2+"/*", "create", "read", "update", "delete"),
		rule("secret/metadata/tenants/org-b/"+dst1, "list"),
		rule("secret/metadata/tenants/org-b/"+dst1+"/*", "create", "read", "update", "delete"),
	}, "\n")
	if g.Policy.HCL() != want {
		t.Errorf("policy =\n%s\nwant\n%s", g.Policy.HCL(), want)
	}
	if g.RoleData["token_ttl"] != "5m" || g.RoleData["token_max_ttl"] != "10m" || g.RoleData["token_no_default_policy"] != true {
		t.Errorf("role = %v", g.RoleData)
	}
	for name, mutate := range map[string]func(*CopyRequest){
		"one org":       func(r *CopyRequest) { r.ToOrg = r.FromOrg },
		"shared target": func(r *CopyRequest) { r.Envs = map[string]string{src2: dst1, pinEnv: dst1} },
		"named env":     func(r *CopyRequest) { r.Envs = map[string]string{"prod": dst1} },
		"no pairs":      func(r *CopyRequest) { r.Envs = nil },
	} {
		r := req
		mutate(&r)
		if _, err := r.Grant(pinLayout(), "system:serviceaccount:a:b", ""); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDestroyRequest_Grant(t *testing.T) {
	g, err := DestroyRequest{Org: pinOrg, Env: pinEnv}.Grant(pinLayout(), "system:serviceaccount:a:b", "10m")
	if err != nil {
		t.Fatal(err)
	}
	dir := "secret/metadata/tenants/" + pinOrg + "/" + pinEnv
	want := []Rule{{Path: dir, Capabilities: []string{"list"}}, {Path: dir + "/*", Capabilities: []string{"delete"}}}
	if !reflect.DeepEqual(g.Policy.Rules, want) || g.Policy.TTL != "10m" {
		t.Errorf("policy = %+v", g.Policy)
	}
	if _, err := (DestroyRequest{Org: pinOrg, Env: "prod"}).Grant(pinLayout(), "system:serviceaccount:a:b", ""); err == nil {
		t.Error("an env that is not an id was accepted")
	}
}
