package cli

// The control plane's vulnerability scan, as a deploy meets it.
//
// On an env whose ledger is a control plane that takes SBOMs
// (vuln-sbom-upload), THE CONTROL PLANE IS AUTHORITATIVE: it scans every SBOM
// the cut uploads, and its findings are the ones `forge vuln list` reads and
// a promotion is judged against (hosted_vuln.go, decision #4). This is keyed
// on the env's ledger, not on where it runs: an env that records its releases
// in a control plane and runs on its own cluster is scanned there the same way
// as one Reliant Cloud hosts. So the deploy:
//
//   - THE CUT leaves the scan to the control plane (cutServerScanner,
//     scanReleaseAtCut): no grype database download (205 MB, ~2 minutes on a
//     machine without one, which is every fresh cloud workspace) and no local
//     scan, unless FORGE_VULN_DB_PULL=always asks for both.
//   - BEFORE THE PROMOTE, when an enforced vuln_gate is about to judge the
//     release, waits a bounded time for the control plane to finish scanning
//     it (awaitHostedScanForGate): the gate refuses a release it has not
//     scanned (vuln_gate_unscanned), and a scan still queued is not a reason
//     to refuse. Past the bound the promotion goes ahead and the gate decides;
//     its refusal then says the scan was pending (explainScanPending).
//   - AFTER THE ROLLOUT, prints the control plane's verdict on the release
//     (deployVulnVerdict), read the way `forge vuln list` reads it. A scan not
//     finished is waited for only within a budget counted from the promote
//     write, so the wait overlaps the rollout and adds to it only when the
//     rollout was quicker than the scan. Never fails the deploy.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/vulnscan"
	"github.com/reliant-labs/forge/pkg/release"
)

// cutServerScanner is the control plane that scans the SBOMs a cut to ledger
// uploads: its endpoint when the env's ledger is a control plane that takes
// them (vuln-sbom-upload, or vuln-findings, which implies it). "" for any
// other env: one with no control plane, one whose control plane takes no
// SBOMs, or one that could not be asked, which the cut scans locally as it
// always has.
func cutServerScanner(ctx context.Context, ledger envLedger) string {
	hs, ok := ledger.Bindings.(*hostedStore)
	if !ok {
		return ""
	}
	f, err := hs.vulnFeatures(ctx)
	if err != nil || !f.acceptsUploads() {
		return ""
	}
	return hs.endpoint
}

// hostedScanTiming bounds the deploy's waits on the control plane's scan.
type hostedScanTiming struct {
	// Poll is the interval between reads of the scan state.
	Poll time.Duration
	// Verdict is the budget for the verdict printed after the rollout,
	// counted from the promote write: the rollout spends it first.
	Verdict time.Duration
	// Gate is how long a promotion an enforced vuln_gate judges waits for
	// a scan still pending.
	Gate  time.Duration
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}

// defaultHostedScanTiming: the control plane's own scan takes p50 5s, p95 33s
// (prod), plus up to a minute on its queue's poll where it does not start on
// upload. The gate waits past that, because a refusal costs a whole redeploy;
// the printed verdict does not, because `forge vuln list` reads it later.
var defaultHostedScanTiming = hostedScanTiming{Poll: 3 * time.Second, Verdict: 30 * time.Second, Gate: 2 * time.Minute}

func (t hostedScanTiming) clock() time.Time {
	if t.now != nil {
		return t.now()
	}
	return time.Now()
}

func (t hostedScanTiming) pause(ctx context.Context, d time.Duration) error {
	if t.sleep != nil {
		return t.sleep(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// hostedScanWatch reads one release's scan state in one env on a control
// plane.
type hostedScanWatch struct {
	reader       hostedVulnReader
	env, version string
	envID        string
	timing       hostedScanTiming
}

func newHostedScanWatch(hs *hostedStore, env, version string, timing hostedScanTiming) *hostedScanWatch {
	declareVulnReadScope(hs.client)
	return &hostedScanWatch{reader: hostedVulnReader{client: hs.client, project: hs.project}, env: env, version: version, timing: timing}
}

// pending is the release's artifacts whose SBOM the control plane holds and
// has not finished scanning, by name. One read of the artifacts alone, scoped
// to the env as every findings read is (hostedVulnSource.releaseFindings).
func (w *hostedScanWatch) pending(ctx context.Context) ([]string, error) {
	if w.envID == "" {
		sum, ok, err := w.reader.envSummary(ctx, w.env)
		if err != nil {
			return nil, err
		}
		if !ok || sum.EnvironmentID == "" {
			return nil, fmt.Errorf("env %q: %w", w.env, errHostedVulnEnvNotFound)
		}
		w.envID = sum.EnvironmentID
	}
	rv, err := w.reader.releaseVulns(ctx, w.version, w.envID, false)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, a := range rv.Artifacts {
		if a.ScanState == wireScanPending {
			out = append(out, a.ArtifactName)
		}
	}
	return out, nil
}

// await reads the scan state until nothing is pending or deadline passes,
// and returns what is still pending then. It always reads at least once.
func (w *hostedScanWatch) await(ctx context.Context, deadline time.Time) ([]string, error) {
	for {
		p, err := w.pending(ctx)
		if err != nil || len(p) == 0 {
			return p, err
		}
		left := deadline.Sub(w.timing.clock())
		if left <= 0 {
			return p, nil
		}
		if err := w.timing.pause(ctx, min(w.timing.Poll, left)); err != nil {
			return p, nil //nolint:nilerr // a cancelled wait reports what it last saw
		}
	}
}

// awaitHostedScanForGate waits, up to timing.Gate, for the control plane to
// finish scanning release version in env, before a vuln_gate that refuses an
// unscanned release judges it. Never an error: a read that fails is a note,
// and the gate then judges what it finds. What is still pending at the bound
// is remembered on hs, so a refusal can say so (explainScanPending).
func awaitHostedScanForGate(ctx context.Context, out io.Writer, hs *hostedStore, env, version string, timing hostedScanTiming) {
	w := newHostedScanWatch(hs, env, version, timing)
	pending, err := w.pending(ctx)
	if err != nil || len(pending) == 0 {
		return
	}
	start := timing.clock()
	fmt.Fprintf(out, "[deploy] vuln_gate: the control plane at %s is still scanning release %s (%s); waiting up to %s, "+
		"since an enforced vuln_gate refuses a release it has not scanned (%s)\n",
		hs.endpoint, version, strings.Join(pending, ", "), timing.Gate, reasonVulnGateUnscanned)
	pending, err = w.await(ctx, hs.scanDeadline(version, timing))
	waited := timing.clock().Sub(start).Round(time.Second)
	switch {
	case err != nil:
		fmt.Fprintf(out, "[deploy] vuln_gate: could not read the scan state of release %s: %s\n", version, oneLine(err.Error(), 200))
	case len(pending) > 0:
		hs.notePendingScan(version, pending, waited)
		fmt.Fprintf(out, "[deploy] vuln_gate: release %s is still not scanned after %s (%s); promoting, and the gate decides\n",
			version, waited, strings.Join(pending, ", "))
	default:
		fmt.Fprintf(out, "[deploy] vuln_gate: the control plane scanned release %s (%s)\n", version, waited)
	}
}

// scanDeadline is when this process stops waiting for the control plane's
// scan of release version: timing.Gate from the first wait of any kind, so
// the wait before a promote and the promote's own retries share one budget.
func (s *hostedStore) scanDeadline(version string, timing hostedScanTiming) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d, ok := s.scanDeadlines[version]; ok {
		return d
	}
	if s.scanDeadlines == nil {
		s.scanDeadlines = map[string]time.Time{}
	}
	d := timing.clock().Add(timing.Gate)
	s.scanDeadlines[version] = d
	return d
}

// promoteRetryingPendingScan sends the Promote request, and sends it again
// while the control plane refuses it vuln_gate_unscanned with
// vuln_scan_pending (every unjudged artifact's scan is queued or running
// there), until the scan budget for the release runs out. A refused promote
// wrote nothing, so the retry is the same request. Any other outcome, and a
// control plane that predates the field (it sends false), returns at once:
// today's behaviour.
func (s *hostedStore) promoteRetryingPendingScan(ctx context.Context, env, version string, req map[string]any, resp any, timing hostedScanTiming) error {
	warn := s.warn
	if warn == nil {
		warn = os.Stderr
	}
	var start time.Time
	for {
		err := s.client.Call(ctx, procPromote, req, resp)
		if err == nil {
			return nil
		}
		w, ok := promoteRefusalOf(err)
		if !ok || w.Reason != reasonVulnGateUnscanned || !w.VulnScanPending {
			return err
		}
		now := timing.clock()
		deadline := s.scanDeadline(version, timing)
		if start.IsZero() {
			start = now
			if deadline.After(now) {
				fmt.Fprintf(warn, "[deploy] vuln_gate: %s refused release %s as not yet scanned, and its scan is still running there; "+
					"retrying the promote for up to %s\n", s.endpoint, version, deadline.Sub(now).Round(time.Second))
			}
		}
		if !deadline.After(now) {
			s.mu.Lock()
			if s.scanPending == nil {
				s.scanPending = map[string]string{}
			}
			s.scanPending[version] = fmt.Sprintf("its scans still queued or running when this deploy's %s wait ran out", timing.Gate)
			s.mu.Unlock()
			return err
		}
		if timing.pause(ctx, min(timing.Poll, deadline.Sub(now))) != nil {
			return err
		}
	}
}

// vulnWarningReader is a ledger that knows what its control plane said about a
// promotion's vulnerabilities; hostedStore satisfies it, a file ledger has no
// control plane to say anything.
type vulnWarningReader interface {
	VulnerabilityWarning(promotionID string) string
}

// recordedVulnWarning is what the control plane will refuse later in the
// release this command just promoted, read off the Promote response, for the
// --json document: Append already printed it.
func recordedVulnWarning(ledger envLedger, plan promotePlan) string {
	reader, ok := ledger.Bindings.(vulnWarningReader)
	if !ok || plan.Recorded == nil {
		return ""
	}
	return reader.VulnerabilityWarning(plan.Recorded.ID)
}

// notePendingScan remembers that release version was still being scanned
// when this process stopped waiting for it.
func (s *hostedStore) notePendingScan(version string, pending []string, waited time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scanPending == nil {
		s.scanPending = map[string]string{}
	}
	s.scanPending[version] = fmt.Sprintf("%s, after %s", strings.Join(pending, ", "), waited)
}

// explainScanPending adds to a vuln_gate_unscanned refusal of version that
// the control plane was still scanning it when this deploy stopped waiting,
// so the fix is to retry, not to scan. The reason and exit code are the
// control plane's, unchanged.
func (s *hostedStore) explainScanPending(env, version string, refused *promoteRefusedError) {
	if refused == nil || refused.Reason != reasonVulnGateUnscanned {
		return
	}
	s.mu.Lock()
	what, ok := s.scanPending[version]
	s.mu.Unlock()
	if !ok {
		return
	}
	note := fmt.Sprintf("Note: the control plane had not finished scanning release %s (%s). Nothing was promoted; "+
		"once `forge vuln list %s --release %s` shows a verdict, retry: forge env deploy %s %s", version, what, env, version, env, version)
	if refused.Detail == "" {
		refused.Detail = note
		return
	}
	refused.Detail += "\n  " + note
}

// envVulnGate is env's vuln_gate as its declaration resolves it, for an env
// whose ledger is a control plane (the render is the deploy's own, memoized);
// the default policy's for an env whose declaration does not render here. Off
// for any other env: forge judges those in its own promotion check.
func envVulnGate(ctx context.Context, projectDir, env string, ledger envLedger) release.ShapeVulnGate {
	if _, ok := ledger.Bindings.(*hostedStore); !ok {
		return release.ShapeVulnGate{Mode: release.DeliveryOff}
	}
	if !envHasDeclaration(projectDir, env, filepath.Join(projectDir, "deploy", "kcl", env, "main.k")) {
		return release.DefaultDeliveryPolicy().VulnGate
	}
	entities, err := RenderKCL(ctx, projectDir, env)
	if err != nil || entities == nil {
		return release.DefaultDeliveryPolicy().VulnGate
	}
	return entities.DeliveryPolicy.Resolved().VulnGate
}

// awaitScanBeforePromote is runPromote's wait before the write, for an env
// whose control plane judges vuln_gate itself (enforces-vuln-gate) and whose
// vuln_gate is enforce, with no override: the promotion it is about to send
// would be refused vuln_gate_unscanned while the scan is queued. An env forge
// judges is waited for in its own check (checkPromotionVulnGates).
func awaitScanBeforePromote(ctx context.Context, out io.Writer, ledger envLedger, env, version string, gate release.ShapeVulnGate, override string, timing hostedScanTiming) {
	hs, ok := ledger.Bindings.(*hostedStore)
	if !ok || cloud.ClaimableActive() || gate.Mode != release.DeliveryEnforce || strings.TrimSpace(override) != "" {
		return
	}
	f, err := hs.vulnFeatures(ctx)
	if err != nil || !f.EnforcesGate || !f.Findings {
		return
	}
	awaitHostedScanForGate(ctx, out, hs, env, version, timing)
}

// ─── The verdict after the rollout ──────────────────────────────────────────

// The states of hostedVulnScanReport.
const (
	deployScanScanned = "scanned"
	deployScanPending = "pending"
	deployScanUnread  = "unread"
)

// hostedVulnScanReport is the control plane's verdict on the deployed
// release, as the deploy read it after its rollout: the deploy document's
// vulnerabilities.scan.
type hostedVulnScanReport struct {
	// State is scanned (the verdict below is the control plane's), pending
	// (it has not finished scanning Pending) or unread (Reason says why).
	State string `json:"state"`
	// Verdict and Determined are the gate's, as `forge vuln list` reports
	// them; Counts the findings by severity; Blocking the advisories the
	// env's vuln_gate blocks.
	Verdict    string           `json:"verdict,omitempty"`
	Determined bool             `json:"determined"`
	Counts     *vulnscan.Counts `json:"counts,omitempty"`
	Blocking   []string         `json:"blocking,omitempty"`
	Pending    []string         `json:"pending,omitempty"`
	Reason     string           `json:"reason,omitempty"`
	// Next is the command that reads the findings in full.
	Next string `json:"next"`

	env string
	doc *vulnscan.Document
	// rollback: the control plane let the promotion past what vuln_gate
	// blocks because it is a rollback. For the printed line only.
	rollback bool
}

// deployVulnRead is the after-rollout read of one deploy: nil for an env it
// does not apply to.
type deployVulnRead struct {
	hs           *hostedStore
	env, version string
	gate         release.ShapeVulnGate
	// started is when the promotion was written: the verdict's budget is
	// counted from it.
	started time.Time
	timing  hostedScanTiming
	// promotionID is the promotion the deploy wrote, "" when it is unknown.
	promotionID string
}

// newDeployVulnRead is the read for a deploy of version to env, started at
// the promote write. Nil unless the env's ledger is a control plane that
// serves findings (vuln-findings), the env's vuln_gate is not off, the deploy
// is not anonymous, and, when this deploy cut the release, the control plane
// kept its SBOMs (the cut already said why it did not).
func newDeployVulnRead(ctx context.Context, ledger envLedger, env, version string, gate release.ShapeVulnGate, timing hostedScanTiming) *deployVulnRead {
	hs, ok := ledger.Bindings.(*hostedStore)
	if !ok || cloud.ClaimableActive() || gate.Mode == release.DeliveryOff {
		return nil
	}
	if f, err := hs.vulnFeatures(ctx); err != nil || !f.Findings {
		return nil
	}
	if kept, known := sbomUploadOutcome(ctx, hs.endpoint, hs.project, version); known && !kept {
		return nil
	}
	return &deployVulnRead{hs: hs, env: env, version: version, gate: gate, started: timing.clock(), timing: timing}
}

// report puts the verdict on the plan of the promotion the deploy wrote.
func (d *deployVulnRead) report(ctx context.Context, plan *promotePlan, noWait bool) {
	if plan.Recorded != nil {
		d.promotionID = plan.Recorded.ID
	}
	if plan.Vulnerabilities == nil {
		plan.Vulnerabilities = &promotePlanVulns{Features: []string{}}
	}
	plan.Vulnerabilities.Scan = d.verdict(ctx, noWait)
}

// verdict reads the control plane's verdict, waiting for a pending scan only
// until the budget counted from the write runs out (immediately with noWait,
// a deploy that did not wait for its rollout either). Never fails.
func (d *deployVulnRead) verdict(ctx context.Context, noWait bool) *hostedVulnScanReport {
	if d == nil {
		return nil
	}
	r := &hostedVulnScanReport{env: d.env, Next: fmt.Sprintf("forge vuln list %s --release %s", d.env, d.version)}
	deadline := d.started.Add(d.timing.Verdict)
	if noWait {
		deadline = d.timing.clock()
	}
	w := newHostedScanWatch(d.hs, d.env, d.version, d.timing)
	pending, err := w.await(ctx, deadline)
	if err == nil && len(pending) > 0 {
		r.State, r.Pending = deployScanPending, pending
		return r
	}
	var found hostedReleaseFindings
	if err == nil {
		found, err = hostedVulnSource{reader: w.reader, env: d.env}.releaseFindings(ctx, d.version)
	}
	if err != nil {
		r.State, r.Reason = deployScanUnread, deployVulnReadProblem(err)
		return r
	}
	doc := vulnscan.BuildDocument(vulnscan.DocumentInput{
		Env: d.env, Release: d.version, Gate: d.gate, Artifacts: found.Scans, ReleaseFindings: found.Release, Notes: found.Notes,
		Stale: found.Stale, FreshnessFromSource: true, Judged: found.Judged, JudgedBy: found.JudgedBy, Now: d.timing.clock(),
	})
	counts := doc.Counts
	r.State, r.doc = deployScanScanned, &doc
	r.Verdict, r.Determined, r.Counts, r.Blocking = string(doc.Gate.Verdict), doc.Gate.Determined, &counts, doc.Gate.Blocking
	r.rollback = doc.Gate.Determined && doc.Gate.Verdict == vulnscan.VerdictBlock && d.wentOnAsRollback(ctx)
	return r
}

// vulnGateOutcomeRollback is the outcome a control plane records on the
// vuln_gate gate of a promotion it admitted as a rollback.
const vulnGateOutcomeRollback = "rollback"

// wentOnAsRollback reports whether the control plane recorded that it let this
// deploy's promotion past vuln_gate as a rollback. Read from the ledger: the
// promote's own answer does not carry the gates recorded beside it. A read
// that fails says no, and the finding is then printed as it is.
func (d *deployVulnRead) wentOnAsRollback(ctx context.Context) bool {
	if d.promotionID == "" {
		return false
	}
	page, err := d.hs.HistoryPage(ctx, d.env, historyQuery{Release: d.version})
	if err != nil {
		return false
	}
	for _, p := range page.Promotions {
		if p.ID != d.promotionID {
			continue
		}
		return slices.ContainsFunc(p.RecordedGates, func(g release.Gate) bool {
			return g.Name == release.VulnGateGateName && gateDetail(g, "outcome") == vulnGateOutcomeRollback
		})
	}
	return false
}

// deployVulnReadProblem is one line for a read that failed.
func deployVulnReadProblem(err error) string {
	switch {
	case errors.Is(err, errHostedVulnEnvNotFound):
		return "the control plane has no environment of this name to read findings under"
	case hostedErrorHasCode(err, cloud.CodePermissionDenied), hostedErrorHasCode(err, cloud.CodeUnauthenticated):
		return "reading findings needs the vuln:read scope: " + oneLine(err.Error(), 160)
	}
	return oneLine(err.Error(), 200)
}

// renderDeployVulnScan prints the report under the plan's vulnerability
// lines:
//
//	scan      control plane: 0 critical, 2 high, 5 medium, 1 low (1 fixable, 0 KEV) · grype v0.122.1, db 2026-11-20
//	          vuln_gate (prod, enforce): pass
//	          → forge vuln list prod --release v1.7.0
func renderDeployVulnScan(out io.Writer, r *hostedVulnScanReport) {
	if r == nil {
		return
	}
	const indent = "            "
	switch r.State {
	case deployScanPending:
		fmt.Fprintf(out, "  scan      pending: the control plane has not finished scanning %s\n", strings.Join(r.Pending, ", "))
		fmt.Fprintf(out, "%s→ %s\n", indent, r.Next)
		return
	case deployScanUnread:
		fmt.Fprintf(out, "  scan      could not read the control plane's verdict: %s\n", r.Reason)
		fmt.Fprintf(out, "%s→ %s\n", indent, r.Next)
		return
	}
	doc := r.doc
	fmt.Fprintf(out, "  scan      control plane: %s\n", vulnCountsLine(*doc))
	mode := doc.Gate.Mode
	if mode == "" {
		mode = string(release.DeliveryAudit)
	}
	fmt.Fprintf(out, "%svuln_gate (%s, %s): %s\n", indent, r.env, mode, deployVerdictText(*doc, r.rollback))
	if r.rollback {
		fmt.Fprintf(out, "%sthis deploy went on because it is a rollback: %s already ran in %s\n", indent, doc.Release, r.env)
	}
	for _, u := range doc.Coverage.Unscanned {
		fmt.Fprintf(out, "%snot scanned: %s (%s)\n", indent, u.Artifact, u.Reason)
	}
	if len(doc.Gate.Blocking) > 0 {
		fmt.Fprintf(out, "%s→ forge vuln show %s %s --release %s\n", indent, r.env, doc.Gate.Blocking[0], doc.Release)
	}
	fmt.Fprintf(out, "%s→ %s\n", indent, r.Next)
}

// deployVerdictText is the verdict clause of the after-rollout gate line. The
// promotion is done by then: a blocking finding is said as it is, not as a
// refusal, and one a rollback went past as what it does to a new release.
func deployVerdictText(doc vulnscan.Document, rollback bool) string {
	if !doc.Gate.Determined {
		return "could not determine (" + string(doc.Gate.Verdict) + ")"
	}
	switch doc.Gate.Verdict {
	case vulnscan.VerdictBlock:
		if rollback {
			return "would block a new release: " + describeBlocking(doc, 3)
		}
		return "blocks: " + describeBlocking(doc, 3)
	case vulnscan.VerdictWarn:
		return "warn: findings at or above warn_severity, none blocking"
	}
	return string(doc.Gate.Verdict)
}
