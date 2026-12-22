package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/pkg/cloudcred"
	"github.com/reliant-labs/forge/pkg/credentials"
)

// sbomIdentityServer answers ResolveHostedProject (recording each request
// body) and AccessTokenService/ExchangeFederatedToken: exchange "ok" mints
// rlat_oidc-minted, "refuse" answers FailedPrecondition with trOIDCRemedy.
type sbomIdentityServer struct {
	mu        sync.Mutex
	exchange  string
	resolves  []map[string]any
	exchanges []map[string]any
}

func (s *sbomIdentityServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/controlplane.v1.DeployService/ResolveHostedProject":
		s.resolves = append(s.resolves, body)
		_ = json.NewEncoder(w).Encode(map[string]any{"orgId": "org-acme", "projectId": "project-acme", "name": "acme"})
	case "/controlplane.v1.AccessTokenService/ExchangeFederatedToken":
		s.exchanges = append(s.exchanges, body)
		if s.exchange == "ok" {
			// Stay inside the cache's reuse margin: a later test server can
			// reuse this port, but must never inherit this fixture's token.
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "rlat_oidc-minted", "expiresAt": time.Now().Add(30 * time.Second).UTC().Format(time.RFC3339), "scopes": []string{"sbom:write"}})
			return
		}
		connectErr(w, http.StatusBadRequest, cloud.CodeFailedPrecondition, trOIDCRemedy)
	default:
		connectErr(w, http.StatusNotFound, "unimplemented", "no such procedure "+r.URL.Path)
	}
}

// The SBOM target is resolved the way the uploads are addressed: a checkout
// bound to a server project sends that id with the name, as its uploads send
// it as Forge-Project-ID, so the control plane answers through the same
// resolution (and a binding that is not the caller's resolves nothing). An
// unbound checkout sends the name alone.
func TestResolveSBOMTargetNamesTheBoundProject(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, projectID string
		want            map[string]any
	}{
		{"bound", "project-acme", map[string]any{"name": "acme", "projectId": "project-acme"}},
		{"unbound", "", map[string]any{"name": "acme"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := &sbomIdentityServer{}
			hs := httptest.NewServer(srv)
			t.Cleanup(hs.Close)
			ep := cloud.Endpoint{Env: "prod", URL: hs.URL, ProjectName: "acme", ProjectID: tc.projectID}
			target, err := resolveSBOMTarget(context.Background(), cloud.NewClient(ep, cloud.Credential{Token: "rlat_test"}), hs.URL, "acme")
			if err != nil {
				t.Fatal(err)
			}
			if want := `["` + hs.URL + `","org-acme","project-acme"]`; target != want {
				t.Fatalf("target = %s, want %s", target, want)
			}
			if len(srv.resolves) != 1 || !reflect.DeepEqual(srv.resolves[0], tc.want) {
				t.Fatalf("ResolveHostedProject requests %v, want one %v", srv.resolves, tc.want)
			}
		})
	}
}

// sbomStoredLogin stores token as this process's forge login for endpoint,
// in a credentials file of the test's own, with no helper.
func sbomStoredLogin(t *testing.T, endpoint, token string) {
	t.Helper()
	t.Setenv(credentials.EnvForgeHome, t.TempDir())
	t.Setenv(cloudcred.HelperEnv, "")
	t.Setenv(cloud.DefaultTokenEnv, "")
	path, err := cloud.CredentialsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := credentials.Store(path, endpoint, cloud.ClientID, credentials.Credential{Token: token, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

// In a GitHub Actions job granted `id-token: write`, the SBOM upload goes out
// on the job's own identity, exchanged for exactly sbom:write, on the same
// endpoint (so the same project binding), never on the login a runner holds.
// A refused exchange keeps the base credential and says why; an explicit
// token is never traded.
func TestSBOMUploadCallerTakesTheJobsIdentity(t *testing.T) {
	for _, tc := range []struct {
		name     string
		exchange string
		source   cloud.CredentialSource
		wantCI   bool
		wantWhy  bool
		wantSent int
	}{
		{"login, exchange ok", "ok", cloud.SourceLogin, true, false, 1},
		{"login, exchange refused", "refuse", cloud.SourceLogin, false, true, 1},
		{"explicit token", "ok", cloud.SourceEnv, false, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := &sbomIdentityServer{exchange: tc.exchange}
			hs := httptest.NewServer(srv)
			t.Cleanup(hs.Close)
			sbomStoredLogin(t, hs.URL, "rlat_session")
			trOIDCJob(t)
			ep := cloud.Endpoint{Env: "prod", URL: hs.URL, ProjectName: "acme", ProjectID: "project-acme"}
			base := cloud.NewClient(ep, cloud.Credential{Token: "rlat_session", Source: tc.source})
			got, why := sbomUploadCaller(base)
			if (why != "") != tc.wantWhy || (tc.wantWhy && !strings.Contains(why, trOIDCRemedy)) {
				t.Fatalf("refusal %q, want one: %v", why, tc.wantWhy)
			}
			if len(srv.exchanges) != tc.wantSent {
				t.Fatalf("exchanges %v, want %d", srv.exchanges, tc.wantSent)
			}
			for _, x := range srv.exchanges {
				if want := []any{"sbom:write"}; !reflect.DeepEqual(x["scopes"], want) {
					t.Fatalf("exchange asked for %v, want %v", x["scopes"], want)
				}
			}
			up, ok := got.(*cloud.Client)
			if !ok {
				t.Fatalf("upload caller is %T", got)
			}
			if !tc.wantCI {
				if up != base {
					t.Fatalf("upload caller is not the base client: %+v", up.Credential)
				}
				return
			}
			if up == base || up.Credential.Token != "rlat_oidc-minted" || up.Credential.Source != cloud.SourceCIIdentity {
				t.Fatalf("upload credential %+v, want the job's minted token", up.Credential)
			}
			if up.Endpoint != base.Endpoint {
				t.Fatalf("upload endpoint %+v, want the base's %+v (its Forge-Project-ID binding)", up.Endpoint, base.Endpoint)
			}
		})
	}
}

// A new fixture may receive an old fixture's port. Exercise that cache key
// deterministically instead of depending on the OS to reuse a listener port.
func TestSBOMIdentityFixtureDoesNotLeakCachedTokens(t *testing.T) {
	srv := &sbomIdentityServer{exchange: "ok"}
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	sbomStoredLogin(t, hs.URL, "rlat_session")
	trOIDCJob(t)
	base := cloud.NewClient(cloud.Endpoint{Env: "prod", URL: hs.URL}, cloud.Credential{Token: "rlat_session", Source: cloud.SourceLogin})
	if got, why := sbomUploadCaller(base); got == cloudCaller(base) || why != "" {
		t.Fatalf("first exchange: caller %p, refusal %q", got, why)
	}
	srv.mu.Lock()
	srv.exchange = "refuse"
	srv.mu.Unlock()
	if got, why := sbomUploadCaller(base); got != cloudCaller(base) || !strings.Contains(why, trOIDCRemedy) {
		t.Fatalf("refused exchange: caller %p, refusal %q", got, why)
	}
	if len(srv.exchanges) != 2 {
		t.Fatalf("exchanges %v, want two", srv.exchanges)
	}
}

// Outside a GitHub Actions job the upload is called with the base
// credential as it is: no exchange, no new client.
func TestSBOMUploadCallerKeepsTheBaseOutsideCI(t *testing.T) {
	srv := &sbomIdentityServer{exchange: "ok"}
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	sbomStoredLogin(t, hs.URL, "rlat_session")
	t.Setenv("GITHUB_ACTIONS", "")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", "")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "")
	base := cloud.NewClient(cloud.Endpoint{Env: "prod", URL: hs.URL}, cloud.Credential{Token: "rlat_session", Source: cloud.SourceLogin})
	got, why := sbomUploadCaller(base)
	if got != cloudCaller(base) || why != "" || len(srv.exchanges) != 0 {
		t.Fatalf("caller %p (base %p), refusal %q, exchanges %v", got, base, why, srv.exchanges)
	}
}
