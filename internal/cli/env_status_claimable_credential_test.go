package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// THE READ-ONLY STATUS CREDENTIAL (status_credential.go).
//
// An unclaimed deploy stores an rlat_ token (deploy:read + deploy:write) beside
// its claim link. Signed out, `forge env status <env>` used to fail "no
// control-plane credential" although every read it makes is a deploy:read
// call. These tests drive the real status and wait paths against a control
// plane that checks WHICH token each call carried and refuses identity:read,
// as the platform does for that token.

const claimableStatusToken = "rlat_claimable0123456789"

// statusControlPlane is a control plane holding one claimable env, "prod",
// serving the status reads. It records every call with the bearer it carried.
type statusControlPlane struct {
	mu    sync.Mutex
	calls []statusCall
	// bearer is the only token it accepts; any other is 401.
	bearer string
	// failWith, when set, answers every call with this Connect error.
	failWith *statusFailure
	// promoted is whether the env has a promotion (a bound release).
	promoted bool
}

type statusCall struct{ Proc, Auth string }

type statusFailure struct {
	status int
	code   string
	reason string
}

func (f *statusControlPlane) procs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		out = append(out, c.Proc)
	}
	return out
}

func (f *statusControlPlane) called(proc string) bool {
	for _, p := range f.procs() {
		if strings.HasSuffix(p, "/"+proc) {
			return true
		}
	}
	return false
}

func (f *statusControlPlane) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.calls = append(f.calls, statusCall{Proc: r.URL.Path, Auth: r.Header.Get("Authorization")})
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if f.failWith != nil {
		w.Header().Set(cloud.ReasonHeader, f.failWith.reason)
		w.WriteHeader(f.failWith.status)
		_ = json.NewEncoder(w).Encode(map[string]string{"code": f.failWith.code, "message": f.failWith.reason})
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+f.bearer {
		connectErr(w, http.StatusUnauthorized, "unauthenticated", "bad token")
		return
	}
	switch strings.TrimPrefix(r.URL.Path, "/controlplane.v1.") {
	case "DeployService/ListEnvironments":
		_, _ = w.Write([]byte(`{"environments":[{"id":"env-9","name":"prod","project":"shop"}]}`))
	case "DeployService/ListPromotions":
		if !f.promoted {
			_, _ = w.Write([]byte(`{"promotions":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"promotions":[{"id":"promo-1","environmentId":"env-9","releaseVersion":"v1","kind":"` + wireKindPromote + `",` +
			`"resolvedArtifacts":{"api":"` + sha("a") + `"},"createdAt":"2026-12-17T10:00:00Z"}]}`))
	case "DeployService/ListRollbackFloors":
		_, _ = w.Write([]byte(`{"floors":[]}`))
	case "DeployService/GetRollout":
		_, _ = w.Write([]byte(`{"rollout":{"promotion":{"id":"promo-1","releaseVersion":"v1"},"phase":"` + wireRolloutPhaseSucceeded + `",` +
			`"convergesPromotions":true,"workloads":[{"name":"api","artifact":"api","pinnedDigest":"` + sha("a") + `",` +
			`"observedDigest":"` + sha("a") + `","observedState":"DEPLOY_OBSERVED_STATE_READY","phase":"` + wireRolloutPhaseSucceeded + `"}]}}`))
	case "IdentityService/GetIdentityStatus":
		// identity:read is not in a claimable deploy's token.
		connectErr(w, http.StatusForbidden, "permission_denied", "this machine credential does not carry the identity:read scope")
	case "DeployService/GetLiveView", "DeployService/GetCapabilities", "DeployService/GetTelemetryExportStatus",
		"DeployService/ListReleases", "DeployService/GetRelease", "DeployService/ListConvergences", "DeployService/GetEnvironmentShape":
		connectErr(w, http.StatusNotFound, "unimplemented", "not served by this fake")
	default:
		connectErr(w, http.StatusNotFound, "unimplemented", "no such procedure "+r.URL.Path)
	}
}

// claimableStatusProject is a signed-out checkout whose env prod declares a
// control plane at url, with this machine's claimable deploy of it stored.
func claimableStatusProject(t *testing.T, cp *statusControlPlane, store bool) cloud.Endpoint {
	t.Helper()
	isolatedCredentials(t)
	t.Setenv("FORGE_CREDENTIAL_HELPER", "")
	t.Setenv(cloud.DefaultTokenEnv, "")
	cp.bearer = claimableStatusToken
	srv := httptest.NewServer(cp)
	t.Cleanup(srv.Close)

	dir := newLedgerTestProject(t, "shop")
	declareEnvDir(t, dir, "prod")
	t.Chdir(dir)
	withProjectName(t, "shop")
	t.Setenv("FORGE_KCL_RENDER_FIXTURE", writeKCLFixture(t,
		`{"output":{"control_plane":{"type":"control_plane","endpoint":"`+srv.URL+`","claimable":true},`+
			`"workloads":[{"name":"api","kind":"service","image":"api","runtime":{"type":"hosted"},"spec":{"kind":"service"}}]}}`))

	ep, err := cloud.ResolveEndpoint("prod", &cloud.Declaration{Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if store {
		now := time.Now()
		if _, err := cloud.StoreClaimable(ep, "shop", "prod", cloud.ClaimableDeploy{
			AccessToken: claimableStatusToken, ClaimURL: "https://app.example/claim#rcl_x",
			ExpiresAt: now.Add(72 * time.Hour), PurgeAfter: now.Add(10 * 24 * time.Hour),
		}, now); err != nil {
			t.Fatal(err)
		}
	}
	return ep
}

func runStatusJSON(t *testing.T, env string) (envStatusDocument, string, error) {
	t.Helper()
	var err error
	out := captureStdout(t, func() {
		err = runEnvStatusRelease(context.Background(), env, envStatusOptions{JSON: true, Resolver: stubResolver{}})
	})
	var doc envStatusDocument
	if strings.TrimSpace(out) == "" && err != nil {
		// A refusal before any verdict (no credential, a dead token) is an
		// error with no document, as it always was.
		return doc, out, err
	}
	if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil {
		t.Fatalf("not one JSON document (%v):\n%s", jerr, out)
	}
	return doc, out, err
}

// The bug: signed out, with this machine's claimable deploy stored, status
// reads the env with that deploy's token and reports it as such. Both modes.
func TestEnvStatus_ReadsAnUnclaimedDeployWithItsStoredToken(t *testing.T) {
	testkit.Slow(t, "execs git")
	cp := &statusControlPlane{promoted: true}
	claimableStatusProject(t, cp, true)

	doc, raw, err := runStatusJSON(t, "prod")
	if err != nil {
		t.Fatalf("status of a live claimable env failed signed out: %v\n%s", err, raw)
	}
	if !doc.Bound || doc.Release != "v1" || doc.Tally.Match != 1 {
		t.Errorf("document = bound %v release %q tally %+v, want bound v1 with 1 match", doc.Bound, doc.Release, doc.Tally)
	}
	if doc.Credential != statusCredentialClaimable {
		t.Errorf("credential = %q, want %q: the document must say which credential read it", doc.Credential, statusCredentialClaimable)
	}
	if doc.Identity != nil {
		t.Errorf("identity = %+v: it needs identity:read, so it is not read, never reported as a failure", doc.Identity)
	}
	if cp.called("GetIdentityStatus") {
		t.Error("GetIdentityStatus was called with a claimable token that cannot hold identity:read")
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	for _, c := range cp.calls {
		if c.Auth != "Bearer "+claimableStatusToken {
			t.Errorf("%s carried %q, want the stored claimable token", c.Proc, c.Auth)
		}
		if strings.Contains(c.Proc, "Promote") || strings.Contains(c.Proc, "Cut") || strings.Contains(c.Proc, "Record") ||
			strings.Contains(c.Proc, "Ensure") || strings.Contains(c.Proc, "Import") {
			t.Errorf("a status read made the write call %s", c.Proc)
		}
	}
}

func TestEnvStatus_TextNamesTheClaimableCredential(t *testing.T) {
	testkit.Slow(t, "execs git")
	cp := &statusControlPlane{promoted: true}
	claimableStatusProject(t, cp, true)
	var err error
	out := captureStdout(t, func() {
		err = runEnvStatusRelease(context.Background(), "prod", envStatusOptions{Resolver: stubResolver{}})
	})
	if err != nil {
		t.Fatalf("status: %v\n%s", err, out)
	}
	if !strings.Contains(out, "read with this machine's claimable deploy credential") {
		t.Errorf("text status does not say it was read with the claimable credential:\n%s", out)
	}
	if strings.Contains(out, "no control-plane credential") || strings.Contains(out, "no release binding") {
		t.Errorf("a live claimable env read as signed out / unbound:\n%s", out)
	}
}

// A promoted-nothing env is still read, and the note is said in text and JSON.
func TestEnvStatus_AnUnpromotedClaimableEnvIsUnboundNotUnreadable(t *testing.T) {
	testkit.Slow(t, "execs git")
	cp := &statusControlPlane{promoted: false}
	claimableStatusProject(t, cp, true)
	doc, _, err := runStatusJSON(t, "prod")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if doc.Bound || doc.Credential != statusCredentialClaimable {
		t.Errorf("bound=%v credential=%q, want unbound, read with the claimable credential", doc.Bound, doc.Credential)
	}
}

// Signed out with NO stored deploy: the original refusal stands, exit 2.
func TestEnvStatus_WithoutAStoredDeployTheOriginalRefusalStands(t *testing.T) {
	testkit.Slow(t, "execs git")
	cp := &statusControlPlane{promoted: true}
	claimableStatusProject(t, cp, false)
	_, _, err := runStatusJSON(t, "prod")
	if err == nil || !errors.Is(err, cloud.ErrNoCredential) {
		t.Fatalf("err = %v, want the no-credential refusal", err)
	}
	if len(cp.procs()) != 0 {
		t.Errorf("a signed-out status with no stored deploy still called the control plane: %v", cp.procs())
	}
}

// A login always wins: with one, the stored claimable token is not used.
func TestEnvStatus_ALoginWinsOverTheStoredClaimableToken(t *testing.T) {
	cp := &statusControlPlane{}
	ep := claimableStatusProject(t, cp, true)
	t.Setenv(cloud.DefaultTokenEnv, "rlat_login0123456789")
	cred, err := resolveStatusCredential("prod", ep)
	if err != nil || cred.Source == cloud.SourceClaimable || cred.Token != "rlat_login0123456789" {
		t.Fatalf("credential = %+v, %v; want the login's token", cred, err)
	}
}

// The write paths never fall back to the stored token.
func TestWriteCredentialNeverFallsBackToTheStoredClaimableToken(t *testing.T) {
	cp := &statusControlPlane{}
	ep := claimableStatusProject(t, cp, true)
	if _, err := resolveWriteCredential("prod", ep); !errors.Is(err, cloud.ErrNoCredential) {
		t.Fatalf("a write path resolved a credential signed out: err = %v, want ErrNoCredential", err)
	}
	if _, err := resolveStatusCredential("prod", ep); err != nil {
		t.Fatalf("the read-only path must fall back to the stored token: %v", err)
	}
	// A stored deploy of ANOTHER env is not this env's.
	if _, err := resolveStatusCredential("staging", ep); !errors.Is(err, cloud.ErrNoCredential) {
		t.Fatalf("env staging resolved prod's stored token: err = %v", err)
	}
}

// ledgerFor (every deploy, promote and import path) keeps the strict rule.
func TestLedgerFor_NeverUsesTheStoredClaimableToken(t *testing.T) {
	testkit.Slow(t, "execs git")
	cp := &statusControlPlane{promoted: true}
	claimableStatusProject(t, cp, true)
	_, err := ledgerFor(context.Background(), projectDirForKCL(), "prod")
	if err == nil || !errors.Is(err, cloud.ErrNoCredential) {
		t.Fatalf("ledgerFor err = %v: the deploy ledger must not borrow the stored claimable token", err)
	}
	if len(cp.procs()) != 0 {
		t.Errorf("control plane was called without a credential: %v", cp.procs())
	}
}

// The wait target, for --wait and --promotion.
func TestEnvWait_ReadsAnUnclaimedDeployWithItsStoredToken(t *testing.T) {
	testkit.Slow(t, "execs git")
	cp := &statusControlPlane{promoted: true}
	claimableStatusProject(t, cp, true)

	var (
		report envWaitReport
		err    error
	)
	out := captureStdout(t, func() {
		report, err = waitForRollout(context.Background(), "prod", envWaitOptions{Once: true})
	})
	if err != nil {
		t.Fatalf("a signed-out wait of a claimable env failed: %v", err)
	}
	if report.Credential != statusCredentialClaimable || report.EnvironmentID != "env-9" {
		t.Errorf("report credential=%q env=%q, want claimable / env-9", report.Credential, report.EnvironmentID)
	}
	if report.Identity != nil || cp.called("GetIdentityStatus") {
		t.Errorf("identity was read (%+v) with a token that lacks identity:read", report.Identity)
	}
	var text strings.Builder
	renderEnvWaitText(&text, report)
	if !strings.Contains(text.String(), "claimable deploy credential") {
		t.Errorf("wait text does not name the credential:\n%s\n%s", out, text.String())
	}
}

// A claimed deploy (its token revoked) or an expired one is exit 2 with the
// claimed / expired message, never a generic failure or a release verdict.
func TestEnvStatus_ClaimedAndExpiredDeploysSayWhy(t *testing.T) {
	testkit.Slow(t, "execs git")
	for _, tc := range []struct {
		name   string
		fail   statusFailure
		wantIn string
	}{
		{"claimed", statusFailure{http.StatusBadRequest, "failed_precondition", cloud.ReasonClaimableClaimed}, "was claimed"},
		{"revoked by the claim", statusFailure{http.StatusUnauthorized, "unauthenticated", cloud.ReasonAccessTokenRevoked}, "was claimed"},
		{"expired", statusFailure{http.StatusUnauthorized, "unauthenticated", cloud.ReasonAccessTokenExpired}, "no longer accepted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := &statusControlPlane{promoted: true, failWith: &tc.fail}
			claimableStatusProject(t, cp, true)
			_, _, err := runStatusJSON(t, "prod")
			if err == nil || !strings.Contains(err.Error(), tc.wantIn) {
				t.Fatalf("err = %v, want it to say %q", err, tc.wantIn)
			}
			if got := exitCodeForError(err); got != exitUndetermined {
				t.Errorf("exit = %d, want %d: forge could not look, which says nothing about the release", got, exitUndetermined)
			}
		})
	}
}

// signInToRead degrades only a permission refusal.
func TestSignInToRead_OnlyDegradesAPermissionRefusal(t *testing.T) {
	denied := &cloud.Error{HTTPStatus: http.StatusForbidden, Code: cloud.CodePermissionDenied, Message: "no secrets scope"}
	if got := signInToRead(denied, "telemetry export status"); !strings.Contains(got, "forge login") {
		t.Errorf("a permission refusal = %q, want a sign-in-to-read line", got)
	}
	if got := signInToRead(errors.New("boom"), "x"); got != "" {
		t.Errorf("a non-refusal degraded to %q; it must keep failing as it did", got)
	}
}
