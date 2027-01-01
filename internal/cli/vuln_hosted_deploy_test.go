package cli

import (
	"bytes"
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
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/release"
)

// ─── The cut ────────────────────────────────────────────────────────────────

// An env whose control plane scans the SBOMs the cut uploads is left to it:
// no database download, no grype, no scan, one line saying who scans.
func TestCutLeavesTheScanToAControlPlaneThatTakesSBOMs(t *testing.T) {
	h, projectDir := cutHarness(t, gatingPin, false)
	pol := enforcePolicy()
	var log bytes.Buffer
	v := scanReleaseAtCut(context.Background(), cutVulnInput{
		ProjectDir: projectDir, Env: "prod", Hosted: true, Entities: &KCLEntities{DeliveryPolicy: &pol},
		Release: cutRelease(t, h), Log: &log, ServerScanner: "https://cp.test",
	})
	var out bytes.Buffer
	printCutVulnVerdict(&out, v)
	want := "[build] vulnerabilities: scanned by the control plane at https://cp.test from the uploaded SBOMs, not on this machine " +
		"(verdict: forge vuln list prod --release v1.7.0; FORGE_VULN_DB_PULL=always scans here too)\n"
	if out.String() != want {
		t.Errorf("cut output:\n%s\nwant:\n%s", out.String(), want)
	}
	if h.scans != 0 || h.listingHit != 0 || len(h.installs) != 0 || log.Len() != 0 {
		t.Errorf("the cut scanned %d times, read the database listing %d times, installed %v, logged %q", h.scans, h.listingHit, h.installs, log.String())
	}
}

// FORGE_VULN_DB_PULL=always scans on this machine too, database download
// included, exactly as an env with no control plane.
func TestCutLocalScanOptInScansAControlPlaneEnvHere(t *testing.T) {
	h, projectDir := cutHarness(t, gatingPin, false)
	pol := enforcePolicy()
	var log bytes.Buffer
	v := scanReleaseAtCut(context.Background(), cutVulnInput{
		ProjectDir: projectDir, Env: "prod", Hosted: true, Entities: &KCLEntities{DeliveryPolicy: &pol},
		Release: cutRelease(t, h), Log: &log, ServerScanner: "https://cp.test", LocalScan: true,
	})
	var out bytes.Buffer
	printCutVulnVerdict(&out, v)
	if !strings.Contains(log.String(), "downloading it once") || h.scans == 0 {
		t.Errorf("the opt-in did not fetch and scan (scans %d): %s", h.scans, log.String())
	}
	if !strings.Contains(out.String(), "blocks: CVE-2026-4738") || !strings.Contains(out.String(), "advisory: the env's control plane") {
		t.Errorf("%s", out.String())
	}
}

// A release with no SBOM has nothing to upload: the cut says so, as before,
// whoever scans.
func TestCutWithNoSBOMSaysSoEvenWhereTheControlPlaneScans(t *testing.T) {
	_, projectDir := cutHarness(t, gatingPin, false)
	pol := enforcePolicy()
	v := scanReleaseAtCut(context.Background(), cutVulnInput{ProjectDir: projectDir, Env: "prod", Entities: &KCLEntities{DeliveryPolicy: &pol},
		Release: sbomRelease(false), ServerScanner: "https://cp.test"})
	if v == nil || v.ServerScanner != "" || v.NotScanned != "no artifact has an SBOM" {
		t.Errorf("verdict = %+v", v)
	}
}

func TestCutLocalScanForced(t *testing.T) {
	t.Parallel()
	for value, want := range map[string]bool{
		"": false, "always": true, " ALWAYS ": true, "on": true, "true": true, "1": true, "yes": true,
		"never": false, "off": false, "false": false, "0": false, "no": false, "sometimes": false,
	} {
		getenv := func(k string) string {
			if k == envVulnDBPull {
				return value
			}
			return ""
		}
		if got := cutLocalScanForced(getenv); got != want {
			t.Errorf("FORGE_VULN_DB_PULL=%q: local scan forced = %v, want %v", value, got, want)
		}
		// The opt-out keeps working beside it.
		if got, off := cutDBPullDisabled(false, getenv), map[string]bool{"never": true, "off": true, "false": true, "0": true, "no": true}[value]; got != off {
			t.Errorf("FORGE_VULN_DB_PULL=%q: pull disabled = %v, want %v", value, got, off)
		}
	}
}

// Who scans is the env's LEDGER: a control plane that takes SBOMs, whatever
// runs the env. One that takes none, or could not be asked, and a machine
// ledger, leave the scan to the cut.
func TestCutServerScanner(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		features []string
		noCaps   bool
		want     bool
	}{
		{"sbom upload", []string{hostedVulnFeatureSBOMUpload}, false, true},
		{"findings imply upload", []string{hostedVulnFeatureFindings}, false, true},
		{"no vulnerability features", []string{"something-else"}, false, false},
		{"predates GetCapabilities", nil, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeVulnService{features: tc.features, noCapabilities: tc.noCaps}
			srv := httptest.NewServer(fake)
			t.Cleanup(srv.Close)
			// A self-managed env: the control plane records its releases
			// and runs none of it.
			l := hostedLedger(cloud.NewClient(cloud.Endpoint{Env: "prod", URL: srv.URL}, cloud.Credential{Token: "rlat_test"}), srv.URL, "acme", deploytarget.HostedEnvSelfManaged)
			got := cutServerScanner(context.Background(), l)
			if (got == srv.URL) != tc.want || (got != "" && got != srv.URL) {
				t.Errorf("cutServerScanner = %q, want scanner %v", got, tc.want)
			}
		})
	}
	if got := cutServerScanner(context.Background(), envLedger{Bindings: memBindingStoreForVulnPlan{}}); got != "" {
		t.Errorf("a machine ledger: cutServerScanner = %q", got)
	}
}

// ─── The scan's state, waited on ────────────────────────────────────────────

// scanClock is a hostedScanTiming's clock: each pause moves it, then runs
// onSleep, which is where a test lets the control plane finish its scan.
type scanClock struct {
	mu  sync.Mutex
	now time.Time
	// onSleep runs at each pause, after the clock moved.
	onSleep func(time.Time)
}

func (c *scanClock) timing(poll, verdict, gate time.Duration) hostedScanTiming {
	return hostedScanTiming{
		Poll: poll, Verdict: verdict, Gate: gate,
		now: func() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now },
		sleep: func(_ context.Context, d time.Duration) error {
			c.mu.Lock()
			c.now = c.now.Add(d)
			now := c.now
			c.mu.Unlock()
			if c.onSleep != nil {
				c.onSleep(now)
			}
			return nil
		},
	}
}

// pendingFindings is hostedFindings with api still being scanned.
func pendingFindings() *fakeVulnService {
	fake := hostedFindings("sha256:" + strings.Repeat("a", 64))
	fake.features = append(fake.features, hostedVulnFeatureSBOMUpload)
	setScanState(fake, "VULNERABILITY_SCAN_STATE_PENDING")
	return fake
}

func setScanState(fake *fakeVulnService, state string) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.releaseVulns["v1.0.0"]["artifacts"].([]map[string]any)[0]["scanState"] = state
}

func scanStore(t *testing.T, fake *fakeVulnService) *hostedStore {
	t.Helper()
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	l := hostedLedger(cloud.NewClient(cloud.Endpoint{Env: "prod", URL: srv.URL}, cloud.Credential{Token: "rlat_test"}), srv.URL, "acme", deploytarget.HostedEnvPersistent)
	return l.Bindings.(*hostedStore)
}

// The gate's wait polls until the control plane has scanned the release,
// and says so.
func TestGateWaitsForAPendingScan(t *testing.T) {
	t.Parallel()
	fake := pendingFindings()
	hs := scanStore(t, fake)
	clock := &scanClock{now: vulnTestNow}
	start := clock.now
	clock.onSleep = func(now time.Time) {
		if now.Sub(start) >= 9*time.Second {
			setScanState(fake, "VULNERABILITY_SCAN_STATE_SCANNED")
		}
	}
	var out bytes.Buffer
	awaitHostedScanForGate(context.Background(), &out, hs, "prod", "v1.0.0", clock.timing(3*time.Second, 30*time.Second, 2*time.Minute))
	got := out.String()
	if !strings.Contains(got, "is still scanning release v1.0.0 (api); waiting up to 2m0s") || !strings.Contains(got, "the control plane scanned release v1.0.0 (9s)") {
		t.Errorf("%s", got)
	}
	if fake.count("controlplane.v1.VulnerabilityService/GetVulnerabilitySummary") != 1 {
		t.Errorf("the env's id was read %d times, want once", fake.count("controlplane.v1.VulnerabilityService/GetVulnerabilitySummary"))
	}
	var refused promoteRefusedError
	refused.Reason = reasonVulnGateUnscanned
	hs.explainScanPending("prod", "v1.0.0", &refused)
	if refused.Detail != "" {
		t.Errorf("a scan that finished was explained as pending: %s", refused.Detail)
	}
}

// Past its bound the gate's wait gives up, and the control plane's
// vuln_gate_unscanned refusal then says the scan was pending: retry, do not
// scan.
func TestGateWaitIsBoundedAndExplainsTheRefusal(t *testing.T) {
	t.Parallel()
	fake := pendingFindings()
	hs := scanStore(t, fake)
	clock := &scanClock{now: vulnTestNow}
	var out bytes.Buffer
	awaitHostedScanForGate(context.Background(), &out, hs, "prod", "v1.0.0", clock.timing(3*time.Second, 30*time.Second, 10*time.Second))
	if got := clock.now.Sub(vulnTestNow); got != 10*time.Second {
		t.Errorf("waited %s, want the 10s bound", got)
	}
	if !strings.Contains(out.String(), "release v1.0.0 is still not scanned after 10s (api); promoting, and the gate decides") {
		t.Errorf("%s", out.String())
	}
	refused := &promoteRefusedError{Reason: reasonVulnGateUnscanned, Detail: "prod's vuln_gate is enforce, and release v1.0.0 is not scanned"}
	hs.explainScanPending("prod", "v1.0.0", refused)
	if !strings.Contains(refused.Detail, "the control plane had not finished scanning release v1.0.0 (api, after 10s)") ||
		!strings.Contains(refused.Detail, "retry: forge env deploy prod v1.0.0") || !strings.HasPrefix(refused.Detail, "prod's vuln_gate is enforce") {
		t.Errorf("detail = %s", refused.Detail)
	}
	other := &promoteRefusedError{Reason: reasonVulnGateBlocked}
	hs.explainScanPending("prod", "v1.0.0", other)
	if other.Detail != "" {
		t.Errorf("a blocked refusal was explained as a pending scan: %s", other.Detail)
	}
}

// The wait before the write runs only where it can matter: a control plane
// that enforces vuln_gate, an enforce mode, and no override.
func TestScanWaitBeforePromoteOnlyWhereTheGateWouldRefuse(t *testing.T) {
	t.Parallel()
	enforce := release.DefaultDeliveryPolicy().VulnGate
	audit := enforce
	audit.Mode = release.DeliveryAudit
	for _, tc := range []struct {
		name     string
		enforces bool
		gate     release.ShapeVulnGate
		override string
		waits    bool
	}{
		{"enforcing control plane, enforce", true, enforce, "", true},
		{"enforcing control plane, audit", true, audit, "", false},
		{"enforcing control plane, overridden", true, enforce, "known; fixing in v1.0.1", false},
		{"control plane that does not enforce", false, enforce, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := pendingFindings()
			if tc.enforces {
				fake.features = append(fake.features, hostedVulnFeatureEnforcesGate)
			}
			hs := scanStore(t, fake)
			clock := &scanClock{now: vulnTestNow}
			var out bytes.Buffer
			awaitScanBeforePromote(context.Background(), &out, envLedger{Bindings: hs, Releases: hs, Hosted: true}, "prod", "v1.0.0", tc.gate, tc.override, clock.timing(3*time.Second, 30*time.Second, 6*time.Second))
			if waited := clock.now.After(vulnTestNow); waited != tc.waits {
				t.Errorf("waited = %v, want %v: %s", waited, tc.waits, out.String())
			}
		})
	}
}

// The forge-judged gate of a ledger-only env waits before it reads the
// control plane's findings; an enforcing control plane is judged there and
// forge waits for nothing here.
func TestLedgerOnlyGateWaitsBeforeReadingFindings(t *testing.T) {
	t.Parallel()
	rel := &release.Release{Version: "v1.0.0"}
	fake := pendingFindings()
	hs := scanStore(t, fake)
	waited := false
	if _, _, judgedThere := hostedPromoteVulnSource(context.Background(), hs, "prod", rel, func() { waited = true }); judgedThere || !waited {
		t.Errorf("judgedThere = %v, waited = %v", judgedThere, waited)
	}
	fake = pendingFindings()
	fake.features = append(fake.features, hostedVulnFeatureEnforcesGate)
	hs = scanStore(t, fake)
	waited = false
	if _, _, judgedThere := hostedPromoteVulnSource(context.Background(), hs, "prod", rel, func() { waited = true }); !judgedThere || waited {
		t.Errorf("an enforcing control plane: judgedThere = %v, waited = %v", judgedThere, waited)
	}
}

// ─── The verdict after the rollout ──────────────────────────────────────────

func verdictRead(t *testing.T, fake *fakeVulnService, clock *scanClock, verdictBudget time.Duration) *deployVulnRead {
	t.Helper()
	hs := scanStore(t, fake)
	d := newDeployVulnRead(context.Background(), envLedger{Bindings: hs, Releases: hs, Hosted: true}, "prod", "v1.0.0",
		release.DefaultDeliveryPolicy().VulnGate, clock.timing(3*time.Second, verdictBudget, 2*time.Minute))
	if d == nil {
		t.Fatal("no verdict read for a control plane that serves findings")
	}
	return d
}

// A scanned release: the control plane's counts and verdict, printed under
// the plan, and in the deploy document.
func TestDeployPrintsTheControlPlanesVerdict(t *testing.T) {
	t.Parallel()
	fake := hostedFindings("sha256:" + strings.Repeat("a", 64))
	clock := &scanClock{now: vulnTestNow}
	r := verdictRead(t, fake, clock, 30*time.Second).verdict(context.Background(), false)
	if r.State != deployScanScanned || r.Verdict != "block" || !r.Determined || r.Counts == nil || r.Counts.Critical != 1 || r.Counts.Low != 1 ||
		strings.Join(r.Blocking, ",") != "CVE-2026-1111" || r.Next != "forge vuln list prod --release v1.0.0" {
		t.Errorf("report = %+v", r)
	}
	var out bytes.Buffer
	renderPlanVulns(&out, &promotePlanVulns{Note: "it serves their findings (forge vuln list)", Scan: r})
	got := out.String()
	for _, want := range []string{
		"  scan      control plane: 1 critical, 0 high, 0 medium, 1 low (1 fixable, 0 KEV) · grype v0.122.1",
		"            vuln_gate (prod, enforce): blocks: CVE-2026-1111 in golang.org/x/net v0.17.0 (fixed in v0.23.0)",
		"            not scanned: web (no SBOM recorded on the control plane)",
		"            → forge vuln show prod CVE-2026-1111 --release v1.0.0",
		"            → forge vuln list prod --release v1.0.0",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("render lacks %q:\n%s", want, got)
		}
	}
	if clock.now != vulnTestNow {
		t.Errorf("a scanned release was waited on (%s)", clock.now.Sub(vulnTestNow))
	}
}

// A rollback the control plane let past vuln_gate says so: the finding is what
// it does to a new release, and the deploy went on because it is a rollback.
// Everything else keeps the plain verdict, and the document is the same.
func TestDeployVerdictSaysARollbackWentOn(t *testing.T) {
	t.Parallel()
	const plain = "vuln_gate (prod, enforce): blocks: CVE-2026-1111 in golang.org/x/net v0.17.0 (fixed in v0.23.0)\n"
	const wentOn = "vuln_gate (prod, enforce): would block a new release: CVE-2026-1111 in golang.org/x/net v0.17.0 (fixed in v0.23.0)\n" +
		"            this deploy went on because it is a rollback: v1.0.0 already ran in prod\n"
	promotion := func(id, gate, outcome string) map[string]any {
		return map[string]any{"id": id, "releaseVersion": "v1.0.0", "kind": "DEPLOY_PROMOTION_KIND_PROMOTE", "createdAt": vulnTestNow,
			"resolvedArtifacts": map[string]string{"api": sha("f")},
			"recordedGates":     []map[string]any{{"name": gate, "status": "failed", "details": map[string]any{"outcome": outcome}}}}
	}
	document := ""
	for _, tc := range []struct {
		name, promotionID string
		promotions        []map[string]any
		want              string
	}{
		{"a rollback", "p-2", []map[string]any{promotion("p-2", "vuln_gate", "rollback"), promotion("p-1", "vuln_gate", "passed")}, wentOn},
		{"an override", "p-2", []map[string]any{promotion("p-2", "vuln_gate", "overridden")}, plain},
		{"another gate's rollback", "p-2", []map[string]any{promotion("p-2", "license_gate", "rollback")}, plain},
		{"an earlier promotion's rollback", "p-2", []map[string]any{promotion("p-2", "vuln_gate", "audit"), promotion("p-1", "vuln_gate", "rollback")}, plain},
		{"a history that cannot be read", "p-2", nil, plain},
		{"no recorded promotion", "", []map[string]any{promotion("p-2", "vuln_gate", "rollback")}, plain},
	} {
		fake := hostedFindings("sha256:" + strings.Repeat("a", 64))
		fake.next = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/ListEnvironments"):
				_ = json.NewEncoder(w).Encode(map[string]any{"environments": []map[string]any{{"id": "env-prod", "name": "prod", "project": "acme"}}})
			case strings.HasSuffix(r.URL.Path, "/ListPromotions") && tc.promotions != nil:
				_ = json.NewEncoder(w).Encode(map[string]any{"promotions": tc.promotions})
			default:
				connectErr(w, http.StatusServiceUnavailable, "unavailable", "try again")
			}
		})
		d := verdictRead(t, fake, &scanClock{now: vulnTestNow}, 30*time.Second)
		d.promotionID = tc.promotionID
		r := d.verdict(context.Background(), false)
		var out bytes.Buffer
		renderDeployVulnScan(&out, r)
		if !strings.Contains(out.String(), tc.want) || (tc.want == plain && strings.Contains(out.String(), "rollback")) {
			t.Errorf("%s: printed\n%s\nwant\n%s", tc.name, out.String(), tc.want)
		}
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if document == "" {
			document = string(raw)
		}
		if string(raw) != document {
			t.Errorf("%s: the document changed:\n%s\nwant\n%s", tc.name, raw, document)
		}
	}
}

// The same through a whole deploy: prod went v1 -> v2 and goes back to v1. The
// promote's answer carries no recorded gates, so the line comes from the
// ledger, of the promotion this deploy wrote.
func TestDeployBackPastTheVulnGateSaysItIsARollback(t *testing.T) {
	var wait capturedWait
	wait.install(t)
	deploys, _ := hostedPromoteFixture(t, "v1", "v2")
	vulns := hostedFindings(sha("a"))
	vulns.releaseVulns["v1"] = vulns.releaseVulns["v1.0.0"]
	vulns.releaseVulns["v1"]["releaseVersion"] = "v1"
	vulns.summary = []map[string]any{{"environmentId": "env-prod-uuid", "environmentName": "prod", "releaseVersion": "v1"}}
	vulns.next = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deploys.ServeHTTP(w, r)
		if !strings.HasSuffix(r.URL.Path, "/Promote") {
			return
		}
		deploys.mu.Lock()
		defer deploys.mu.Unlock()
		list := deploys.promotions["env-prod-uuid"]
		list[len(list)-1].RecordedGates = []wireGate{{Name: "vuln_gate", Status: "failed", Details: map[string]any{"outcome": "rollback"}}}
	})
	out, err := runHostedPromote(t, scanStore(t, vulns), "v1", promoteOptions{Follow: waitByDefault()})
	if err != nil {
		t.Fatalf("deploy: %v\n%s", err, out)
	}
	for _, want := range []string{"would block a new release: CVE-2026-1111", "this deploy went on because it is a rollback: v1 already ran in prod"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// A scan still pending is waited for within the budget counted from the
// write, so a rollout that took longer leaves no wait at all; past it the
// deploy says "pending" and how to read the verdict later.
func TestDeployVerdictWaitOverlapsTheRollout(t *testing.T) {
	t.Parallel()
	// The rollout took 10s of a 30s budget, and the scan lands 6s later.
	fake := pendingFindings()
	clock := &scanClock{now: vulnTestNow}
	d := verdictRead(t, fake, clock, 30*time.Second)
	clock.now = clock.now.Add(10 * time.Second)
	rolloutDone := clock.now
	clock.onSleep = func(now time.Time) {
		if now.Sub(rolloutDone) >= 6*time.Second {
			setScanState(fake, "VULNERABILITY_SCAN_STATE_SCANNED")
		}
	}
	if r := d.verdict(context.Background(), false); r.State != deployScanScanned {
		t.Errorf("report = %+v", r)
	}
	if extra := clock.now.Sub(rolloutDone); extra != 6*time.Second {
		t.Errorf("waited %s after the rollout, want 6s", extra)
	}

	// The rollout outlasted the budget: one read, no wait.
	fake = pendingFindings()
	clock = &scanClock{now: vulnTestNow}
	d = verdictRead(t, fake, clock, 30*time.Second)
	clock.now = clock.now.Add(2 * time.Minute)
	rolloutDone = clock.now
	r := d.verdict(context.Background(), false)
	if r.State != deployScanPending || strings.Join(r.Pending, ",") != "api" || clock.now != rolloutDone {
		t.Errorf("report = %+v, waited %s", r, clock.now.Sub(rolloutDone))
	}
	var out bytes.Buffer
	renderDeployVulnScan(&out, r)
	if out.String() != "  scan      pending: the control plane has not finished scanning api\n            → forge vuln list prod --release v1.0.0\n" {
		t.Errorf("%q", out.String())
	}

	// --no-wait waits for nothing.
	fake = pendingFindings()
	clock = &scanClock{now: vulnTestNow}
	if r := verdictRead(t, fake, clock, 30*time.Second).verdict(context.Background(), true); r.State != deployScanPending || clock.now != vulnTestNow {
		t.Errorf("--no-wait: report = %+v, waited %s", r, clock.now.Sub(vulnTestNow))
	}
}

// A read that fails is a line, never a failed deploy.
func TestDeployVerdictReadFailureIsANote(t *testing.T) {
	t.Parallel()
	fake := hostedFindings("sha256:" + strings.Repeat("a", 64))
	fake.refuse = true
	r := verdictRead(t, fake, &scanClock{now: vulnTestNow}, 30*time.Second).verdict(context.Background(), false)
	if r.State != deployScanUnread || !strings.Contains(r.Reason, "vuln:read") {
		t.Errorf("report = %+v", r)
	}
	var out bytes.Buffer
	renderDeployVulnScan(&out, r)
	if !strings.HasPrefix(out.String(), "  scan      could not read the control plane's verdict: reading findings needs the vuln:read scope") {
		t.Errorf("%s", out.String())
	}
}

// No read where there is nothing to read: a control plane that serves no
// findings, a vuln_gate that is off, a machine ledger, or SBOMs this deploy's
// cut could not upload.
func TestNoDeployVerdictWhereThereIsNothingToRead(t *testing.T) {
	t.Parallel()
	timing := (&scanClock{now: vulnTestNow}).timing(time.Second, time.Second, time.Second)
	gate := release.DefaultDeliveryPolicy().VulnGate
	fake := hostedFindings("sha256:" + strings.Repeat("a", 64))
	fake.features = []string{hostedVulnFeatureSBOMUpload}
	hs := scanStore(t, fake)
	if d := newDeployVulnRead(context.Background(), envLedger{Bindings: hs, Hosted: true}, "prod", "v1.0.0", gate, timing); d != nil {
		t.Error("read a control plane that serves no findings")
	}
	hs = scanStore(t, hostedFindings("sha256:"+strings.Repeat("a", 64)))
	off := gate
	off.Mode = release.DeliveryOff
	if d := newDeployVulnRead(context.Background(), envLedger{Bindings: hs, Hosted: true}, "prod", "v1.0.0", off, timing); d != nil {
		t.Error("read an env whose vuln_gate is off")
	}
	if d := newDeployVulnRead(context.Background(), envLedger{Bindings: memBindingStoreForVulnPlan{}}, "prod", "v1.0.0", gate, timing); d != nil {
		t.Error("read a machine ledger")
	}
	ctx := withSBOMUploadOutcomes(context.Background())
	noteSBOMUploadOutcome(ctx, hs.endpoint, hs.project, "v1.0.0", false)
	if d := newDeployVulnRead(ctx, envLedger{Bindings: hs, Hosted: true}, "prod", "v1.0.0", gate, timing); d != nil {
		t.Error("read a release whose SBOMs the control plane did not keep")
	}
}

// A ledger-only env refused vuln_gate_unscanned over the control plane's
// findings points at the control plane's scan, never at a local one: a local
// scan does not change what the gate judges.
func TestLedgerOnlyUnscannedRefusalPointsAtTheControlPlane(t *testing.T) {
	t.Parallel()
	fake := pendingFindings()
	// A scan still pending has found nothing yet.
	fake.releaseVulns["v1.0.0"]["findings"] = []map[string]any{}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	l := hostedLedger(cloud.NewClient(cloud.Endpoint{Env: "prod", URL: srv.URL}, cloud.Credential{Token: "rlat_test"}), srv.URL, "acme", deploytarget.HostedEnvSelfManaged)
	rel := &release.Release{Version: "v1.0.0", Provenance: &release.Provenance{ForgeVersion: gatingPin}, Artifacts: map[string]release.Artifact{
		"api": {Kind: release.KindOCI, Mode: release.ModeShared, Digests: map[string]string{release.SharedVariant: sha("1")}},
	}}
	ledger := envLedger{Bindings: l.Bindings, Releases: oneRelease{rel: rel}, Hosted: true, Mixed: true}
	pol := release.DefaultDeliveryPolicy()
	pol.ProvenanceSBOM.Mode = release.DeliveryAudit
	// Ask is false: a --plan, which waits for nothing.
	_, err := checkPromotionVulnGates(context.Background(), &bytes.Buffer{}, t.TempDir(), ledger, &pol, promotionCheckInput{Env: "prod", Version: "v1.0.0"})
	var refused *promoteRefusedError
	if !errors.As(err, &refused) || refused.Reason != reasonVulnGateUnscanned {
		t.Fatalf("err = %v, want a %s refusal", err, reasonVulnGateUnscanned)
	}
	for _, want := range []string{
		"The scan is the control plane's (" + srv.URL + "), not this machine's: a scan pending there finishes on its own",
		"forge vuln list prod --release v1.0.0, then retry: forge env deploy prod v1.0.0",
	} {
		if !strings.Contains(refused.Detail, want) {
			t.Errorf("detail lacks %q:\n%s", want, refused.Detail)
		}
	}
	if strings.Contains(refused.Detail, "forge vuln db pull") || strings.Contains(refused.Detail, "forge vuln scan") {
		t.Errorf("detail advises a local scan:\n%s", refused.Detail)
	}
}

// promoteCaller answers Promote with refusals, in order, then success.
type promoteCaller struct {
	mu       sync.Mutex
	refusals []error
	calls    int
}

func (p *promoteCaller) Call(_ context.Context, procedure string, _, _ any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if procedure != procPromote {
		return errors.New("unexpected " + procedure)
	}
	p.calls++
	if len(p.refusals) == 0 {
		return nil
	}
	err := p.refusals[0]
	p.refusals = p.refusals[1:]
	return err
}

func unscannedRefusal(t *testing.T, pending bool) error {
	t.Helper()
	detail, err := json.Marshal(map[string]any{"reason": reasonVulnGateUnscanned, "detail": "release v1.0.0 is not scanned", "vulnScanPending": pending})
	if err != nil {
		t.Fatal(err)
	}
	return &cloud.Error{Code: cloud.CodeFailedPrecondition, Reason: reasonVulnGateUnscanned, Message: "refused",
		Details: []cloud.ErrorDetail{{Type: promoteRefusalType, Debug: detail}}}
}

// A vuln_gate_unscanned refusal with vuln_scan_pending is retried until the
// control plane's scan lets the promote through, within the scan budget the
// wait before the promote already started; without the field (an older
// control plane) it is final at once; past the budget it is final and says
// the scan was still running.
func TestPromoteRetriesARefusalWhoseScanIsPending(t *testing.T) {
	t.Parallel()
	newStore := func(c *promoteCaller, clock *scanClock, gate time.Duration) (*hostedStore, hostedScanTiming, *bytes.Buffer) {
		var warn bytes.Buffer
		return &hostedStore{client: c, endpoint: "https://cp.test", warn: &warn}, clock.timing(3*time.Second, 30*time.Second, gate), &warn
	}

	// Pending twice, then admitted: two retries, 6s.
	c := &promoteCaller{refusals: []error{unscannedRefusal(t, true), unscannedRefusal(t, true)}}
	clock := &scanClock{now: vulnTestNow}
	hs, timing, warn := newStore(c, clock, 2*time.Minute)
	if err := hs.promoteRetryingPendingScan(context.Background(), "prod", "v1.0.0", map[string]any{}, &struct{}{}, timing); err != nil {
		t.Fatalf("err = %v", err)
	}
	if c.calls != 3 || clock.now.Sub(vulnTestNow) != 6*time.Second {
		t.Errorf("calls = %d after %s, want 3 after 6s", c.calls, clock.now.Sub(vulnTestNow))
	}
	if !strings.Contains(warn.String(), "refused release v1.0.0 as not yet scanned, and its scan is still running there; retrying the promote for up to 2m0s") {
		t.Errorf("%s", warn.String())
	}

	// An older control plane: vuln_scan_pending false, one call, today's refusal.
	c = &promoteCaller{refusals: []error{unscannedRefusal(t, false)}}
	clock = &scanClock{now: vulnTestNow}
	hs, timing, _ = newStore(c, clock, 2*time.Minute)
	if err := hs.promoteRetryingPendingScan(context.Background(), "prod", "v1.0.0", map[string]any{}, &struct{}{}, timing); err == nil || c.calls != 1 || clock.now != vulnTestNow {
		t.Errorf("err = %v, calls = %d, waited %s", err, c.calls, clock.now.Sub(vulnTestNow))
	}

	// The budget is shared: the wait before the promote spent 8s of 10s,
	// so the retries get 2s, and the refusal then says the scan was running.
	var refusals []error
	for range 10 {
		refusals = append(refusals, unscannedRefusal(t, true))
	}
	c = &promoteCaller{refusals: refusals}
	clock = &scanClock{now: vulnTestNow}
	hs, timing, _ = newStore(c, clock, 10*time.Second)
	hs.scanDeadline("v1.0.0", timing)
	clock.now = clock.now.Add(8 * time.Second)
	err := hs.promoteRetryingPendingScan(context.Background(), "prod", "v1.0.0", map[string]any{}, &struct{}{}, timing)
	if err == nil || clock.now.Sub(vulnTestNow) != 10*time.Second || c.calls != 2 {
		t.Fatalf("err = %v, calls = %d, at %s; want a refusal after 2 calls at 10s", err, c.calls, clock.now.Sub(vulnTestNow))
	}
	refused := hs.refusalFromWire("prod", err)
	if refused == nil || !refused.VulnScanPending {
		t.Fatalf("refusal = %+v, want vuln_scan_pending read", refused)
	}
	hs.explainScanPending("prod", "v1.0.0", refused)
	if !strings.Contains(refused.Detail, "its scans still queued or running when this deploy's 10s wait ran out") {
		t.Errorf("detail = %s", refused.Detail)
	}
}
