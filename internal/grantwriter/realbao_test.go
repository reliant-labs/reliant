package grantwriter

// The writer against a REAL OpenBao (dev mode), holding the policy StorePolicy
// renders and nothing more. It proves what the unit tests cannot: that the
// store accepts what the writer writes, that each grant allows what it says and
// no more, that every refusal leaves the store unchanged, and that the writer's
// own token cannot do what the writer is not meant to do.
//
// Gated by -short (it boots a container). Run it alone:
//
//	go test -count=1 -run TestRealStore -v ./internal/grantwriter/

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/reliant-labs/forge/internal/testdocker"
	"github.com/reliant-labs/forge/internal/testhost"
	"github.com/reliant-labs/forge/pkg/secretaccess"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// rootToken is this run's own: OpenBao listens on the host's loopback.
var rootToken = rand.Text()

const (
	openbaoImage = "quay.io/openbao/openbao:2.6.2"

	issuerURL = "https://kubernetes.default.svc"
	base      = "https://bao.example.com"
	readerAud = base + "/c/local"

	controllerSA = "system:serviceaccount:platform:controller"
	otherSA      = "system:serviceaccount:platform:other"
	exportSA     = "system:serviceaccount:platform:exporter"
	writerSA     = "system:serviceaccount:openbao:forge-grant-writer"

	orgA     = "org-a"
	orgB     = "org-b"
	envOne   = "11111111-1111-4111-8111-111111111111"
	envTwo   = "22222222-2222-4222-8222-222222222222"
	envStore = "99999999-9999-4999-8999-999999999999" // reserved: the store's own

	storeDir = "tenants/platform/" + envStore

	outsidePolicy = "outside-grant"
	unrelatedRole = "unrelated-role"
	anyPolicy     = "path \"sys/health\" {\n  capabilities = [\"read\"]\n}\n"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type fixture struct {
	bao    string // store base URL, ending in /v1/
	key    *rsa.PrivateKey
	pubPEM string
	server *Server
	api    *httptest.Server
	audit  *syncBuffer
}

func send(t *testing.T, url string, header http.Header, method string, body []byte) (int, map[string]any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, r)
	if err != nil {
		t.Fatal(err)
	}
	req.Header = header
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// store calls OpenBao with token.
func (f *fixture) store(t *testing.T, token, method, path string, payload any) (int, map[string]any) {
	t.Helper()
	var body []byte
	if payload != nil {
		var err error
		if body, err = json.Marshal(payload); err != nil {
			t.Fatal(err)
		}
	}
	h := http.Header{}
	if token != "" {
		h.Set("X-Vault-Token", token)
	}
	return send(t, f.bao+path, h, method, body)
}

func (f *fixture) root(t *testing.T, method, path string, payload any) map[string]any {
	t.Helper()
	code, out := f.store(t, rootToken, method, path, payload)
	if code/100 != 2 {
		t.Fatalf("%s %s = %d: %v", method, path, code, out)
	}
	data, _ := out["data"].(map[string]any)
	return data
}

// envPolicies are the env-* policies the store holds.
func (f *fixture) envPolicies(t *testing.T) []string {
	t.Helper()
	keys, _ := f.root(t, "LIST", "sys/policies/acl", nil)["keys"].([]any)
	var out []string
	for _, k := range keys {
		if s := fmt.Sprint(k); strings.HasPrefix(s, "env-") {
			out = append(out, s)
		}
	}
	return out
}

func (f *fixture) jwt(t *testing.T, key *rsa.PrivateKey, aud, sub string) string {
	t.Helper()
	now := time.Now()
	s, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": issuerURL, "aud": []string{aud}, "sub": sub,
		"iat": now.Unix(), "nbf": now.Add(-time.Minute).Unix(), "exp": now.Add(20 * time.Minute).Unix(),
	}).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// login returns a store token for a role, failing the test if refused.
func (f *fixture) login(t *testing.T, mount, role, aud, sub string) string {
	t.Helper()
	code, out := f.store(t, "", http.MethodPost, "auth/"+mount+"/login",
		map[string]any{"role": role, "jwt": f.jwt(t, f.key, aud, sub)})
	if code != http.StatusOK {
		t.Fatalf("login %s/%s as %s = %d: %v", mount, role, sub, code, out)
	}
	return out["auth"].(map[string]any)["client_token"].(string)
}

// ask calls the writer as the service account sub, with a raw JSON body.
func (f *fixture) ask(t *testing.T, sub, method, path, body string) (int, map[string]any) {
	t.Helper()
	return f.askWith(t, f.jwt(t, f.key, DefaultCallerAudience, sub), method, path, body)
}

func (f *fixture) askWith(t *testing.T, bearer, method, path, body string) (int, map[string]any) {
	t.Helper()
	h := http.Header{}
	if bearer != "" {
		h.Set("Authorization", "Bearer "+bearer)
	}
	var raw []byte
	if body != "" {
		raw = []byte(body)
	}
	return send(t, f.api.URL+path, h, method, raw)
}

func (f *fixture) must(t *testing.T, sub, method, path, body string) map[string]any {
	t.Helper()
	code, out := f.ask(t, sub, method, path, body)
	if code != http.StatusOK {
		t.Fatalf("%s %s %s = %d: %v", method, path, body, code, out)
	}
	return out
}

func (f *fixture) wantStore(t *testing.T, token string, want int, method, path string, payload any) {
	t.Helper()
	code, out := f.store(t, token, method, path, payload)
	if (want == 200 && code/100 != 2) || (want != 200 && code != want) {
		t.Errorf("%s %s = %d, want %d: %v", method, path, code, want, out)
	}
}

func startStore(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("-short: boots an OpenBao container; runs in task test")
	}
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("docker is not available")
	}
	if err := testhost.PullDockerImage(context.Background(), openbaoImage); err != nil {
		t.Skipf("cannot pull %s: %v", openbaoImage, err)
	}
	testdocker.ReapStale(t, "grantwriter", time.Hour)
	args := append([]string{"run", "-d", "--rm"}, testdocker.Labels("grantwriter")...)
	args = append(args, testdocker.Publish(8200)...)
	args = append(args, "-e", "BAO_DEV_ROOT_TOKEN_ID="+rootToken, "-e", "BAO_DEV_LISTEN_ADDRESS=0.0.0.0:8200",
		openbaoImage, "server", "-dev")
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker run: %v\n%s", err, out)
	}
	id := strings.TrimSpace(string(out))
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-fv", id).Run() })
	url := fmt.Sprintf("http://127.0.0.1:%d/v1/", testdocker.PublishedPort(t, id, 8200))
	testkit.Eventually(t, "openbao is ready", func() bool {
		code, _ := send(t, url+"sys/health", http.Header{}, http.MethodGet, nil)
		return code == http.StatusOK
	}, testkit.Within(time.Minute))
	return url
}

// newFixture sets the store up as a deployment would: the store's own mount,
// the writer's policy and role, one role per caller, an unrelated role, another
// cluster the store already trusts, and some values.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{bao: startStore(t), audit: &syncBuffer{}}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	f.key, f.pubPEM = key, string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))

	trust := map[string]any{"jwt_validation_pubkeys": []string{f.pubPEM}, "bound_issuer": issuerURL}
	for _, mount := range []string{"jwt-local", "jwt-hub"} {
		f.root(t, http.MethodPost, "sys/auth/"+mount, map[string]any{"type": "jwt"})
		f.root(t, http.MethodPut, "auth/"+mount+"/config", trust)
	}
	writer := StorePolicy("jwt-local", []string{"local", "hub"})
	f.root(t, http.MethodPut, writer.Path(), writer.Payload())
	f.root(t, http.MethodPut, "auth/jwt-local/role/"+DefaultStoreRole, map[string]any{
		"role_type": "jwt", "user_claim": "sub", "bound_audiences": []string{readerAud},
		"bound_subject": writerSA, "token_policies": []string{PolicyName}, "token_ttl": "15m",
	})
	for name, sub := range map[string]string{"controller": controllerSA, "other": otherSA} {
		f.root(t, http.MethodPut, "auth/jwt-local/role/"+CallerRolePrefix+name, CallerRole(DefaultCallerAudience, sub))
	}
	f.root(t, http.MethodPut, "sys/policies/acl/"+outsidePolicy, map[string]any{"policy": anyPolicy})
	f.root(t, http.MethodPut, "auth/jwt-local/role/"+unrelatedRole, CallerRole("x", "system:serviceaccount:a:b"))
	for _, path := range []string{
		"tenants/" + orgA + "/" + envOne + "/A_KEY", "tenants/" + orgA + "/" + envOne + "/B_KEY",
		"tenants/" + orgA + "/" + envTwo + "/A_KEY", storeDir + "/RESERVED_KEY",
	} {
		f.root(t, http.MethodPut, "secret/data/"+path, map[string]any{"data": map[string]any{"value": "v"}})
	}

	jwtFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(jwtFile, []byte(f.jwt(t, f.key, readerAud, writerSA)), 0o600); err != nil {
		t.Fatal(err)
	}
	f.server, err = New(Config{
		Store: StoreConfig{Address: strings.TrimSuffix(f.bao, "/v1/"), JWTFile: jwtFile},
		Layout: secretaccess.Layout{ReaderMount: "jwt-local", ReaderAudience: readerAud,
			ClusterAudienceBase: base},
		EnvIDs:           EnvIDsUUID,
		ReservedClusters: []string{"hub"},
		ReservedDirs:     []Dir{{Org: "platform", Env: envStore}},
		Callers: []Caller{
			{Name: "controller", Subject: controllerSA, Clusters: true,
				Readers: []secretaccess.Reader{
					{Purpose: "deployer", Subject: controllerSA, TokenTTL: "15m", TokenMaxTTL: "1h"},
					{Purpose: "workflow-http", Subject: controllerSA, TokenTTL: "60s", MaxNames: 1, Expires: "8s"},
				},
				Copy: &Actor{}, Destroy: &Actor{}},
			{Name: "other", Subject: otherSA, Readers: []secretaccess.Reader{
				{Purpose: "telemetry-export", Subject: exportSA, TokenTTL: "15m"},
			}},
		},
	}, slog.New(slog.NewJSONHandler(f.audit, nil)))
	if err != nil {
		t.Fatal(err)
	}
	f.api = httptest.NewServer(f.server.Handler())
	t.Cleanup(f.api.Close)
	return f
}

func readBody(org, env string, names ...string) string {
	raw, _ := json.Marshal(secretaccess.ReadRequest{Org: org, Env: env, Names: names})
	return string(raw)
}

func nsBody(org, env, cluster, namespace string, names ...string) string {
	raw, _ := json.Marshal(secretaccess.NamespaceReadRequest{Org: org, Env: env, Cluster: cluster, Namespace: namespace, Names: names})
	return string(raw)
}

func value(org, env, name string) string {
	return "secret/data/tenants/" + org + "/" + env + "/" + name
}

func TestRealStore_EveryRequestAndRefusal(t *testing.T) {
	f := newFixture(t)
	deployerKey := "/v1/reads/deployer?org=" + orgA + "&env=" + envOne

	t.Run("only a declared caller's own token authenticates", func(t *testing.T) {
		stranger, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		for name, bearer := range map[string]string{
			"no token":                "",
			"not a token":             "nonsense",
			"a store-audience token":  f.jwt(t, f.key, readerAud, controllerSA),
			"an undeclared subject":   f.jwt(t, f.key, DefaultCallerAudience, "system:serviceaccount:platform:undeclared"),
			"a key the store refuses": f.jwt(t, stranger, DefaultCallerAudience, controllerSA),
		} {
			if code, out := f.askWith(t, bearer, http.MethodGet, deployerKey, ""); code != http.StatusUnauthorized {
				t.Errorf("%s = %d: %v", name, code, out)
			}
		}
		if code, out := f.ask(t, controllerSA, http.MethodGet, deployerKey, ""); code != http.StatusNotFound {
			t.Errorf("a declared caller = %d: %v, want 404 (nothing granted yet)", code, out)
		}
		// The store itself pins a caller role's subject and audience.
		for name, c := range map[string]struct{ aud, sub string }{
			"another subject":  {DefaultCallerAudience, otherSA},
			"another audience": {readerAud, controllerSA},
		} {
			if code, _ := f.store(t, "", http.MethodPost, "auth/jwt-local/login",
				map[string]any{"role": "grant-caller-controller", "jwt": f.jwt(t, f.key, c.aud, c.sub)}); code/100 == 2 {
				t.Errorf("the store admitted %s to a caller role", name)
			}
		}
		// Logging in to a caller role yields no grant at all.
		token := f.login(t, "jwt-local", "grant-caller-controller", DefaultCallerAudience, controllerSA)
		f.wantStore(t, token, 403, http.MethodGet, value(orgA, envOne, "A_KEY"), nil)
		f.wantStore(t, token, 403, "LIST", "sys/policies/acl", nil)
	})

	t.Run("policy text, policies and role settings are never accepted", func(t *testing.T) {
		valid := strings.TrimSuffix(readBody(orgA, envOne, "A_KEY"), "}")
		for _, extra := range []string{
			`"policy":"path \"sys/health\" { capabilities = [\"read\"] }"`,
			`"token_policies":["` + outsidePolicy + `"]`,
			`"token_policies":"env-x,` + outsidePolicy + `"`,
			`"policies":["` + outsidePolicy + `"]`,
			`"subject":"system:serviceaccount:a:b"`,
			`"token_ttl":"8760h"`,
			`"mount":"sys"`,
		} {
			if code, out := f.ask(t, controllerSA, http.MethodPut, "/v1/reads/deployer", valid+","+extra+"}"); code != http.StatusBadRequest {
				t.Errorf("%s = %d: %v", extra, code, out)
			}
		}
		for name, body := range map[string]string{
			"a second JSON value": readBody(orgA, envOne, "A_KEY") + `{"names":["B_KEY"]}`,
			"a wildcard":          readBody(orgA, envOne, "*"),
			"a prefix wildcard":   readBody(orgA, envOne, "A*"),
			"a slash":             readBody(orgA, envOne, "../"+envTwo+"/A_KEY"),
			"a quote":             readBody(orgA, envOne, "A\" {}\npath \"*"),
			"no names":            readBody(orgA, envOne),
		} {
			if code, out := f.ask(t, controllerSA, http.MethodPut, "/v1/reads/deployer", body); code != http.StatusBadRequest {
				t.Errorf("%s = %d: %v", name, code, out)
			}
		}
		if got := f.envPolicies(t); len(got) != 0 {
			t.Errorf("a refused request wrote %v", got)
		}
	})

	t.Run("reserved directories and mounts are refused", func(t *testing.T) {
		before := f.root(t, http.MethodGet, "auth/jwt-local/config", nil)
		hubBefore := f.root(t, http.MethodGet, "auth/jwt-hub/config", nil)
		cluster := `{"issuer":"https://other.example.com","public_keys":["x"]}`
		for _, c := range []struct {
			method, path, body string
			want               int
		}{
			{http.MethodPut, "/v1/reads/deployer", readBody("platform", envStore, "RESERVED_KEY"), 403},
			{http.MethodPut, "/v1/reads/deployer", readBody("platform", "prod", "RESERVED_KEY"), 400},
			{http.MethodPut, "/v1/reads/deployer", readBody("..", envOne, "RESERVED_KEY"), 400},
			{http.MethodPut, "/v1/destroys", `{"org":"platform","env":"` + envStore + `"}`, 403},
			{http.MethodPut, "/v1/copies/c", `{"from_org":"platform","to_org":"` + orgB + `","envs":{"` + envStore + `":"` + envTwo + `"}}`, 403},
			{http.MethodPut, "/v1/namespace-reads", nsBody(orgA, envOne, "local", "api", "A_KEY"), 403},
			{http.MethodPut, "/v1/namespace-reads", nsBody(orgA, envOne, "hub", "api", "A_KEY"), 403},
			{http.MethodPut, "/v1/clusters/local", cluster, 403},
			{http.MethodPut, "/v1/clusters/hub", cluster, 403},
			{http.MethodDelete, "/v1/clusters/local", "", 403},
			{http.MethodDelete, "/v1/clusters/hub", "", 403},
			{http.MethodPut, "/v1/clusters/edge*", cluster, 400},
		} {
			if code, out := f.ask(t, controllerSA, c.method, c.path, c.body); code != c.want {
				t.Errorf("%s %s %s = %d, want %d: %v", c.method, c.path, c.body, code, c.want, out)
			}
		}
		for mount, want := range map[string]map[string]any{"jwt-local": before, "jwt-hub": hubBefore} {
			if got := f.root(t, http.MethodGet, "auth/"+mount+"/config", nil); fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("%s config changed: %v", mount, got)
			}
		}
		if got := f.envPolicies(t); len(got) != 0 {
			t.Errorf("a refused request wrote %v", got)
		}
	})

	t.Run("a caller gets only what it was declared for", func(t *testing.T) {
		for _, c := range []struct{ sub, method, path, body string }{
			{otherSA, http.MethodPut, "/v1/reads/deployer", readBody(orgA, envOne, "A_KEY")},
			{controllerSA, http.MethodPut, "/v1/reads/telemetry-export", readBody(orgA, envOne, "A_KEY")},
			{controllerSA, http.MethodPut, "/v1/reads/secret-exec", readBody(orgA, envOne, "A_KEY")},
			{otherSA, http.MethodPut, "/v1/copies/c", `{}`},
			{otherSA, http.MethodPut, "/v1/destroys", `{"org":"` + orgA + `","env":"` + envOne + `"}`},
			{otherSA, http.MethodPut, "/v1/clusters/edge", `{}`},
			{otherSA, http.MethodPut, "/v1/namespace-reads", nsBody(orgA, envOne, "edge", "api", "A_KEY")},
		} {
			if code, out := f.ask(t, c.sub, c.method, c.path, c.body); code != http.StatusForbidden {
				t.Errorf("%s %s = %d: %v", c.sub, c.path, code, out)
			}
		}
		if got := f.envPolicies(t); len(got) != 0 {
			t.Errorf("a refused request wrote %v", got)
		}
	})

	t.Run("a namespace reads exactly its names", func(t *testing.T) {
		raw, _ := json.Marshal(secretaccess.ClusterRequest{Issuer: issuerURL, PublicKeys: []string{f.pubPEM}})
		f.must(t, controllerSA, http.MethodPut, "/v1/clusters/edge", string(raw))
		f.must(t, controllerSA, http.MethodPut, "/v1/clusters/edge", string(raw)) // again: converges
		out := f.must(t, controllerSA, http.MethodPut, "/v1/namespace-reads", nsBody(orgA, envOne, "edge", "api", "A_KEY"))
		name := out["name"].(string)
		token := f.login(t, "jwt-edge", name, base+"/c/edge", "system:serviceaccount:api:reliant-secrets")
		f.wantStore(t, token, 200, http.MethodGet, value(orgA, envOne, "A_KEY"), nil)
		f.wantStore(t, token, 403, http.MethodGet, value(orgA, envOne, "B_KEY"), nil)
		f.wantStore(t, token, 403, http.MethodGet, value(orgA, envTwo, "A_KEY"), nil)
	})

	t.Run("a declared reader reads its names, and deleting cuts issued tokens", func(t *testing.T) {
		out := f.must(t, controllerSA, http.MethodPut, "/v1/reads/deployer", readBody(orgA, envOne, "A_KEY", "B_KEY"))
		name := out["name"].(string)
		if want := secretaccess.ReadGrantName("deployer", orgA, envOne, ""); name != want {
			t.Errorf("name = %s, want %s", name, want)
		}
		token := f.login(t, "jwt-local", name, readerAud, controllerSA)
		f.wantStore(t, token, 200, http.MethodGet, value(orgA, envOne, "B_KEY"), nil)
		f.wantStore(t, token, 403, http.MethodGet, "secret/data/"+storeDir+"/RESERVED_KEY", nil)
		got := f.must(t, controllerSA, http.MethodGet, deployerKey, "")
		if !strings.Contains(fmt.Sprint(got["policy"]), "B_KEY") {
			t.Errorf("GET = %v", got)
		}
		f.must(t, controllerSA, http.MethodDelete, deployerKey, "")
		f.wantStore(t, token, 403, http.MethodGet, value(orgA, envOne, "B_KEY"), nil)
		f.must(t, controllerSA, http.MethodDelete, deployerKey, "") // already gone
	})

	t.Run("a one-name grant expires on its own", func(t *testing.T) {
		out := f.must(t, controllerSA, http.MethodPut, "/v1/reads/workflow-http", readBody(orgA, envOne, "A_KEY"))
		name := out["name"].(string)
		token := f.login(t, "jwt-local", name, readerAud, controllerSA)
		f.wantStore(t, token, 200, http.MethodGet, value(orgA, envOne, "A_KEY"), nil)
		testkit.Eventually(t, "the policy expires", func() bool {
			code, _ := f.store(t, token, http.MethodGet, value(orgA, envOne, "A_KEY"), nil)
			return code == http.StatusForbidden
		}, testkit.Within(time.Minute))
	})

	t.Run("a copy reads the source and writes the target, never reading it", func(t *testing.T) {
		body := `{"from_org":"` + orgA + `","to_org":"` + orgB + `","envs":{"` + envOne + `":"` + envTwo + `"}}`
		out := f.must(t, controllerSA, http.MethodPut, "/v1/copies/move-1", body)
		token := f.login(t, "jwt-local", out["name"].(string), readerAud, controllerSA)
		f.wantStore(t, token, 200, "LIST", "secret/metadata/tenants/"+orgA+"/"+envOne, nil)
		f.wantStore(t, token, 200, http.MethodGet, value(orgA, envOne, "A_KEY"), nil)
		f.wantStore(t, token, 200, http.MethodPut, value(orgB, envTwo, "A_KEY"), map[string]any{"data": map[string]any{"value": "v"}})
		f.wantStore(t, token, 200, "LIST", "secret/metadata/tenants/"+orgB+"/"+envTwo, nil)
		f.wantStore(t, token, 403, http.MethodGet, value(orgB, envTwo, "A_KEY"), nil)
		f.wantStore(t, token, 403, http.MethodGet, value(orgA, envTwo, "A_KEY"), nil)
		f.wantStore(t, token, 403, http.MethodPut, value(orgA, envOne, "A_KEY"), map[string]any{"data": map[string]any{"value": "x"}})
	})

	t.Run("a destroy deletes one env and reads nothing", func(t *testing.T) {
		out := f.must(t, controllerSA, http.MethodPut, "/v1/destroys", `{"org":"`+orgA+`","env":"`+envOne+`"}`)
		token := f.login(t, "jwt-local", out["name"].(string), readerAud, controllerSA)
		f.wantStore(t, token, 200, "LIST", "secret/metadata/tenants/"+orgA+"/"+envOne, nil)
		f.wantStore(t, token, 403, http.MethodGet, value(orgA, envOne, "B_KEY"), nil)
		f.wantStore(t, token, 403, http.MethodDelete, "secret/metadata/tenants/"+orgA+"/"+envTwo+"/A_KEY", nil)
		f.wantStore(t, token, 403, http.MethodDelete, "secret/metadata/"+storeDir+"/RESERVED_KEY", nil)
		f.wantStore(t, token, 200, http.MethodDelete, "secret/metadata/tenants/"+orgA+"/"+envOne+"/B_KEY", nil)
	})

	t.Run("the writer's own token is refused everything outside its grants", func(t *testing.T) {
		token := f.login(t, "jwt-local", DefaultStoreRole, readerAud, writerSA)
		policy := map[string]any{"policy": anyPolicy}
		role := CallerRole("x", "system:serviceaccount:a:b")
		for _, c := range []struct {
			method, path string
			payload      any
		}{
			{http.MethodPut, "auth/jwt-local/config", map[string]any{"jwt_validation_pubkeys": []string{f.pubPEM}}},
			{http.MethodDelete, "sys/auth/jwt-local", nil},
			{http.MethodPost, "sys/auth/jwt-local/tune", map[string]any{"description": "x"}},
			{http.MethodPut, "auth/jwt-local/role/" + unrelatedRole, role},
			{http.MethodPut, "auth/jwt-local/role/grant-caller-controller", role},
			{http.MethodPut, "auth/jwt-local/role/" + DefaultStoreRole, role},
			{http.MethodDelete, "auth/jwt-local/role/" + unrelatedRole, nil},
			{http.MethodPut, "sys/policies/acl/" + outsidePolicy, policy},
			{http.MethodPut, "sys/policies/acl/" + PolicyName, policy},
			{http.MethodPut, "sys/policies/acl/unrelated-policy", policy},
			{http.MethodPut, "auth/jwt-hub/config", map[string]any{"jwt_validation_pubkeys": []string{f.pubPEM}}},
			{http.MethodPut, "auth/jwt-hub/role/env-x", role},
			{http.MethodDelete, "sys/auth/jwt-hub", nil},
			{http.MethodPost, "sys/auth/kubernetes", map[string]any{"type": "kubernetes"}},
			{http.MethodPost, "sys/mounts/other", map[string]any{"type": "kv"}},
			{http.MethodGet, value(orgA, envOne, "A_KEY"), nil},
			{http.MethodPut, value(orgA, envOne, "A_KEY"), map[string]any{"data": map[string]any{"value": "x"}}},
			{http.MethodDelete, "secret/metadata/tenants/" + orgA + "/" + envOne + "/A_KEY", nil},
		} {
			f.wantStore(t, token, 403, c.method, c.path, c.payload)
		}
	})

	t.Run("each request wrote one audit line", func(t *testing.T) {
		var sawGrant, sawRefusal bool
		for _, line := range strings.Split(strings.TrimSpace(f.audit.String()), "\n") {
			var l map[string]any
			if err := json.Unmarshal([]byte(line), &l); err != nil {
				t.Fatalf("audit line %q: %v", line, err)
			}
			if l["request"] == "PUT /v1/reads/{purpose}" && l["caller"] == "controller" && l["purpose"] == "deployer" &&
				l["org"] == orgA && l["env"] == envOne && l["status"] == float64(200) && fmt.Sprint(l["names"]) == "[A_KEY B_KEY]" {
				sawGrant = true
			}
			if l["request"] == "PUT /v1/clusters/{id}" && l["cluster"] == "hub" && l["status"] == float64(403) {
				sawRefusal = true
			}
			if strings.Contains(line, "eyJ") {
				t.Errorf("an audit line holds a token: %s", line)
			}
		}
		if !sawGrant || !sawRefusal {
			t.Errorf("grant=%v refusal=%v in:\n%s", sawGrant, sawRefusal, f.audit.String())
		}
	})

	t.Run("the check passes every grant written and reports any other", func(t *testing.T) {
		report, err := f.server.Check(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(report.Findings) != 0 || report.Policies < 3 || report.Roles < 3 {
			t.Fatalf("the writer's own grants: %+v", report)
		}

		exact := "path \"" + value(orgA, envOne, "A_KEY") + "\" {\n  capabilities = [\"read\"]\n}\n"
		extraPath := exact + "path \"secret/data/" + storeDir + "/RESERVED_KEY\" {\n  capabilities = [\"read\"]\n}\n"
		glob := "path \"secret/data/tenants/+/+/*\" {\n  capabilities = [\"read\"]\n}\n"
		for name, text := range map[string]string{"env-extra-path": extraPath, "env-glob": glob, "env-role-a": exact, "env-role-b": exact} {
			f.root(t, http.MethodPut, "sys/policies/acl/"+name, map[string]any{"policy": text})
		}
		roleA := CallerRole("x", "system:serviceaccount:a:b")
		roleA["token_policies"] = "env-role-a," + outsidePolicy
		f.root(t, http.MethodPut, "auth/jwt-local/role/env-role-a", roleA)
		roleB := CallerRole("x", "system:serviceaccount:a:b")
		delete(roleB, "token_policies")
		roleB["policies"] = []string{outsidePolicy}
		f.root(t, http.MethodPut, "auth/jwt-edge/role/env-role-b", roleB)

		before := f.envPolicies(t)
		report, err = f.server.Check(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, finding := range report.Findings {
			got = append(got, finding.Policy+finding.Role)
		}
		if fmt.Sprint(got) != "[env-extra-path env-glob jwt-edge/env-role-b jwt-local/env-role-a]" {
			t.Errorf("findings = %+v", report.Findings)
		}
		if after := f.envPolicies(t); fmt.Sprint(after) != fmt.Sprint(before) {
			t.Errorf("the check changed the store: %v -> %v", before, after)
		}
	})
}
