package cli

// vuln_gate made a real gate, warn first (design doc §1.4, §1.8).
//
// Three places judge a release against an env's delivery_policy.vuln_gate:
//
//   - THE CUT (this file, scanReleaseAtCut): right after the SBOMs are
//     written, grype scans each one and the cut prints a summary and the
//     gate's verdict for the env it was cut for. Advisory everywhere: it never
//     fails a cut. An env whose control plane scans the uploaded SBOMs is
//     left to it (vuln_hosted_deploy.go).
//   - A SELF-HOSTED PROMOTE (vuln_gate_promote.go): forge judges the
//     promotion before its own write, where it judges required_gates, and
//     records the verdict on the promotion. A control-plane env is judged by
//     its control plane (C6); forge does nothing for it there.
//   - THE vuln-sbom GATE STEP (vuln_gate_ci.go): `forge ci vuln-sbom` scans
//     the source tree's lockfiles in `task ci`.
//
// SECURE BY DEFAULT, WARN FIRST. Both schema defaults are enforce (owner,
// 2026-11-26: vulnerability scanning gates every release by default, as lint
// and tests do), so a project that declares nothing is refused a release with
// a KEV or fixable critical, or with no SBOM. Each place grades the mode in
// force, declared or default, through the lint rollout rows vuln-gate and
// sbom-required (internal/cli/lint/rollout_grade.go): while the project's
// forge pin is below the rule's GatesFrom release, enforce is judged as audit
// and says "would block (new in v1.14.0; gates from v1.15.0)". lint.rules
// dials it the way it dials every rule ({vuln-gate: error} gates now,
// {vuln-gate: warn} keeps it a warning), and `mode = "audit"` in the env's
// delivery_policy opts out for good.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/reliant-labs/forge/internal/cli/lint"
	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/vulnscan"
	"github.com/reliant-labs/forge/pkg/release"
)

// vulnGrades are both rules, graded for one project.
type vulnGrades struct {
	// Vuln grades vuln_gate = enforce.
	Vuln lint.RuleGrade
	// SBOM grades provenance_sbom = enforce.
	SBOM lint.RuleGrade
}

// gradeVulnRules grades both rules for the project at projectDir. A project
// whose forge.yaml cannot be read grades as unpinned: nothing says it is
// behind, so the rules gate, as `forge lint` grades it.
func gradeVulnRules(projectDir string) vulnGrades {
	cfg, err := config.LoadProjectDir(projectDir)
	if err != nil {
		cfg = nil
	}
	return gradeVulnRulesFor(cfg)
}

func gradeVulnRulesFor(cfg *config.ProjectConfig) vulnGrades {
	return vulnGrades{
		Vuln: lint.GradeRule(cfg, lint.RuleVulnGate),
		SBOM: lint.GradeRule(cfg, lint.RuleSBOMRequired),
	}
}

// gradedMode is the mode a declared control is judged at under its rule's
// grade: enforce is audit while the rule does not gate. off and audit are
// what they say at any pin.
func gradedMode(declared release.DeliveryMode, g lint.RuleGrade) release.DeliveryMode {
	if declared == "" {
		declared = release.DeliveryAudit
	}
	if declared == release.DeliveryEnforce && !g.Gates {
		return release.DeliveryAudit
	}
	return declared
}

// wouldBlockNote is the suffix a verdict that would refuse, but does not,
// carries: why it does not, and how to make it.
func wouldBlockNote(declared release.DeliveryMode, g lint.RuleGrade) string {
	switch {
	case declared == release.DeliveryEnforce && !g.Gates:
		if g.Dial != "" {
			return "(" + g.Note() + ")"
		}
		return fmt.Sprintf("(%s; gate now with %s)", g.Note(), g.OptIn())
	case declared == release.DeliveryAudit || declared == "":
		return "(mode audit: recorded, never refused)"
	}
	return ""
}

// releaseForgeVersion is the forge that cut rel, "" when the release does not
// say.
func releaseForgeVersion(rel *release.Release) string {
	if rel == nil || rel.Provenance == nil {
		return ""
	}
	return rel.Provenance.ForgeVersion
}

// shippingArtifacts are rel's artifacts an SBOM describes, sorted by name.
func shippingArtifacts(rel *release.Release) []string {
	var out []string
	for name, art := range rel.Artifacts {
		if vulnscan.ShipsCode(name, art) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// sbomEra reports whether rel was cut by a forge that records SBOMs, so the
// ABSENCE of one is something to judge: an artifact names an SBOM ref (ok or
// unavailable), or the forge that cut it is known and does not predate
// sbomFirstRelease. A release an older forge cut is never refused for lacking
// what that forge could not make (§5: "a release cut by an older forge ... is
// never refused by vuln_gate_unscanned until its project's pin gates" — and
// not then either, for an SBOM it could never have).
//
// The era is the release that first cut SBOMs, not the rule's IntroducedIn:
// the rule's row moved to the release that made enforce the default, but a
// release v1.10.0 or v1.11.0 cut could carry an SBOM all the same.
func sbomEra(rel *release.Release, _ lint.RuleGrade) bool {
	for _, name := range shippingArtifacts(rel) {
		if rel.Artifacts[name].SBOM != nil {
			return true
		}
	}
	v, ok := lint.ForgeRelease(releaseForgeVersion(rel))
	if !ok {
		return false
	}
	return semver.Compare(v, sbomFirstRelease) >= 0
}

// sbomFirstRelease is the first forge release whose cut records an SBOM per
// artifact (forge#2468).
const sbomFirstRelease = "v1.10.0"

// ─── The cut ────────────────────────────────────────────────────────────────

// cutVulnDeps are the seams the cut's scan uses; tests replace them.
var cutVulnDeps = defaultVulnDeps

// cutVulnInput is what one cut's scan needs.
type cutVulnInput struct {
	ProjectDir, Env string
	Entities        *KCLEntities
	// Release is the release about to be recorded, its SBOMs set.
	Release *release.Release
	// Hosted reports that the env's ledger is a control plane, whose own
	// scan is authoritative for it.
	Hosted bool
	// Log receives progress (a database download or refresh).
	Log io.Writer
	// NoDBPull is --no-vuln-db-pull (or FORGE_VULN_DB_PULL=never): scan only
	// with a database this machine already has, never download one.
	NoDBPull bool
	// ServerScanner is the control plane that scans the SBOMs this cut
	// uploads: the env's ledger is one that advertises vuln-sbom-upload
	// (cutServerScanner). "" for any other env. Its scan is the one a
	// promotion meets, so the cut neither downloads the database nor scans
	// here unless LocalScan asks it to.
	ServerScanner string
	// LocalScan is FORGE_VULN_DB_PULL=always: scan on this machine as well,
	// even where ServerScanner scans the release.
	LocalScan bool
}

// envVulnDBPull is the machine-wide switch of the cut's database download:
// FORGE_VULN_DB_PULL=never (or off, false, 0, no) opts out; always (or on,
// true, 1, yes) also scans on this machine an env whose control plane scans
// the release itself (cutLocalScanForced). A machine-wide switch beside the
// flag because the database is the machine's, not the project's: an
// air-gapped runner that imports it (`forge vuln db import`) says so once.
const envVulnDBPull = "FORGE_VULN_DB_PULL"

// cutLocalScanForced reports FORGE_VULN_DB_PULL naming the opt-in to the
// local scan: always, on, true, 1 or yes. On an env with no control plane
// those spell what the cut does anyway; on one whose control plane scans
// the release they make the cut download the database and scan here too.
func cutLocalScanForced(getenv func(string) string) bool {
	switch strings.ToLower(strings.TrimSpace(getenv(envVulnDBPull))) {
	case "always", "on", "true", "1", "yes":
		return true
	}
	return false
}

// cutDBPullDisabled reports whether the cut must not download the database:
// the flag, or FORGE_VULN_DB_PULL naming an opt-out.
func cutDBPullDisabled(flag bool, getenv func(string) string) bool {
	if flag {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(getenv(envVulnDBPull))) {
	case "never", "off", "false", "0", "no":
		return true
	}
	return false
}

// cutVulnVerdict is what the cut prints under its release line.
type cutVulnVerdict struct {
	Env    string
	Hosted bool
	// Declared is the env's vuln_gate mode; Grade the vuln-gate rule's.
	Declared release.DeliveryMode
	Grade    lint.RuleGrade
	// NotScanned says why nothing was scanned; Doc is nil then.
	NotScanned string
	Doc        *vulnscan.Document
	// ServerScanner is set when the cut left the scan to the env's control
	// plane (cutVulnInput.ServerScanner); Doc and NotScanned are empty then.
	ServerScanner string
	// Release is the version cut, for the command that reads the control
	// plane's verdict.
	Release string
}

// scanReleaseAtCut scans the SBOMs a cut just generated and judges them by
// the env's vuln_gate. It never fails the cut: anything that keeps it from
// scanning is a "not scanned" line, never an error.
//
// THE DATABASE AT THE CUT. A release is scanned the way it is linted and
// tested: by default. So the cut fetches the database when this machine has
// none (205 MB, unpacking to 3.3 GiB, once per machine and shared by every
// project) and refreshes it when it is more than a day old, with grype's own
// progress line, exactly as `forge vuln scan` does. A cut that recorded "not
// scanned" on every fresh CI runner would leave enforce, the default
// vuln_gate, refusing every promotion `vuln_gate_unscanned`. The opt-out is
// explicit: --no-vuln-db-pull for one cut, FORGE_VULN_DB_PULL=never for a
// machine (an air-gapped runner that imports the database). Then the cut
// scans only with a database already here and otherwise prints "not
// scanned" with the command that fetches it. A download that fails (no
// network, a mirror down) is "not scanned" too: never a failed cut. The
// verdict at the cut is advisory either way (§1.8): the promotion gate
// judges again, and refuses an unscanned release under a graded enforce.
//
// AN ENV WHOSE CONTROL PLANE SCANS THE RELEASE (in.ServerScanner): the
// control plane scans every SBOM the cut uploads, and its verdict is the one
// a promotion meets, so a local scan would only be advisory. It is skipped by
// default, database and all: the download is ~2 minutes on a machine without
// one, which is every fresh cloud workspace and agent sandbox. The deploy
// prints the control plane's verdict after its rollout instead
// (vuln_hosted_deploy.go). FORGE_VULN_DB_PULL=always (in.LocalScan) scans
// here too, exactly as on an env with no control plane.
func scanReleaseAtCut(ctx context.Context, in cutVulnInput) *cutVulnVerdict {
	if in.Release == nil || in.Entities == nil || cloud.ClaimableActive() {
		return nil
	}
	pol := in.Entities.DeliveryPolicy.Resolved()
	// SBOM policy controls required coverage, not scanning evidence that exists.
	if pol.VulnGate.Mode == release.DeliveryOff {
		return nil
	}
	deps := cutVulnDeps()
	grades := gradeVulnRules(in.ProjectDir)
	v := &cutVulnVerdict{Env: in.Env, Hosted: in.Hosted, Declared: pol.VulnGate.Mode, Grade: grades.Vuln}
	withSBOM := 0
	for _, name := range shippingArtifacts(in.Release) {
		if in.Release.Artifacts[name].SBOM.HasSBOM() {
			withSBOM++
		}
	}
	if withSBOM == 0 {
		v.NotScanned = "no artifact has an SBOM"
		return v
	}
	if in.ServerScanner != "" && !in.LocalScan {
		v.ServerScanner, v.Release = in.ServerScanner, in.Release.Version
		return v
	}
	log := in.Log
	if log == nil {
		log = io.Discard
	}
	db, err := deps.openDB(log, true)
	if err != nil {
		v.NotScanned = err.Error()
		return v
	}
	if !db.OnDisk() {
		if in.NoDBPull {
			v.NotScanned = "no vulnerability database on this machine, and the cut was told not to download one (--no-vuln-db-pull or " + envVulnDBPull + "); `forge vuln db pull` downloads it once (~200 MB, shared by every project here)"
			return v
		}
		_, _ = fmt.Fprintln(log, "[build] no vulnerability database on this machine: downloading it once (~200 MB, shared by every project here; --no-vuln-db-pull or "+envVulnDBPull+"=never skips this)")
	}
	local, err := db.Ensure(ctx, vulnscan.EnsureOptions{Fetch: !in.NoDBPull})
	if err != nil {
		v.NotScanned = cutScanProblem(err)
		return v
	}
	store, err := deps.machineLedger(in.ProjectDir)
	if err != nil {
		v.NotScanned = "open this machine's ledger: " + err.Error()
		return v
	}
	_, _ = fmt.Fprintf(log, "[build] scanning %d SBOM(s) for known vulnerabilities (grype, database built %s)\n", withSBOM, local.BuiltAt.Format("2006-01-02"))
	rs, err := vulnscan.ScanRelease(ctx, store, &vulnscan.Scanner{DB: db}, local, in.Release, vulnscan.RescanIfNewer)
	if err != nil {
		v.NotScanned = err.Error()
		return v
	}
	doc := vulnscan.BuildDocument(vulnscan.DocumentInput{
		Env: in.Env, Release: in.Release.Version, Gate: pol.VulnGate, Notes: rs.Notes,
		GradedAs: gradedMode(pol.VulnGate.Mode, grades.Vuln), Artifacts: rs.Artifacts, NotApplicable: rs.NotApplicable, Now: deps.now(),
	})
	v.Doc = &doc
	return v
}

// cutScanProblem is one line for a database or scanner that kept the cut
// from scanning.
func cutScanProblem(err error) string {
	switch {
	case errors.Is(err, vulnscan.ErrScannerMissing):
		return "grype is unavailable on this platform: " + err.Error()
	case errors.Is(err, vulnscan.ErrStale), errors.Is(err, vulnscan.ErrNoDB):
		return err.Error()
	}
	return err.Error()
}

// printCutVulnVerdict prints the verdict under the release line:
//
//	[build] vulnerabilities: 1 critical, 4 high, 11 medium, 0 low (3 fixable, 1 KEV) · grype v0.122.1, db 2026-11-20
//	[build]   vuln_gate (prod, enforce): would block: CVE-2026-1234 in golang.org/x/net v0.30.0 (fixed in 0.33.0) (new in v1.10.0; gates from v1.11.0; …)
//	[build]   → forge vuln show prod CVE-2026-1234 · forge vuln list prod --release v1.7.0
func printCutVulnVerdict(w io.Writer, v *cutVulnVerdict) {
	if v == nil || cloud.ClaimableActive() {
		return
	}
	if v.ServerScanner != "" {
		_, _ = fmt.Fprintf(w, "[build] vulnerabilities: scanned by the control plane at %s from the uploaded SBOMs, not on this machine "+
			"(verdict: forge vuln list %s --release %s; %s=always scans here too)\n", v.ServerScanner, v.Env, v.Release, envVulnDBPull)
		return
	}
	mode := string(v.Declared)
	if mode == "" {
		mode = string(release.DeliveryAudit)
	}
	if v.Doc == nil {
		_, _ = fmt.Fprintf(w, "[build] vulnerabilities: not scanned: %s\n", v.NotScanned)
		_, _ = fmt.Fprintf(w, "[build]   vuln_gate (%s, %s): could not determine%s\n", v.Env, mode, advisorySuffix(v))
		return
	}
	doc := v.Doc
	_, _ = fmt.Fprintf(w, "[build] vulnerabilities: %s\n", vulnCountsLine(*doc))
	_, _ = fmt.Fprintf(w, "[build]   vuln_gate (%s, %s): %s%s\n", v.Env, mode, cutVerdictText(v), advisorySuffix(v))
	for _, u := range doc.Coverage.Unscanned {
		_, _ = fmt.Fprintf(w, "[build]   not scanned: %s (%s)\n", u.Artifact, u.Reason)
	}
	for _, n := range doc.Notes {
		_, _ = fmt.Fprintf(w, "[build]   note: %s\n", n)
	}
	if len(doc.Gate.Blocking) > 0 {
		_, _ = fmt.Fprintf(w, "[build]   → forge vuln show %s %s · forge vuln list %s --release %s\n", v.Env, doc.Gate.Blocking[0], v.Env, doc.Release)
	}
}

// vulnCountsLine is a document's findings by severity, with how many are
// fixable and KEV-listed, and the scanner and database that found them:
//
//	1 critical, 4 high, 11 medium, 0 low (3 fixable, 1 KEV) · grype v0.122.1, db 2026-11-20
func vulnCountsLine(doc vulnscan.Document) string {
	c := doc.Counts
	fixable, kev := 0, 0
	for _, f := range doc.Findings {
		if f.Fixable() {
			fixable++
		}
		if f.KEV {
			kev++
		}
	}
	counts := fmt.Sprintf("%d critical, %d high, %d medium, %d low", c.Critical, c.High, c.Medium, c.Low)
	if c.Unknown > 0 {
		counts += fmt.Sprintf(", %d unknown", c.Unknown)
	}
	if c.Total() > 0 {
		counts += fmt.Sprintf(" (%d fixable, %d KEV)", fixable, kev)
	}
	if !doc.DB.BuiltAt.IsZero() {
		counts += fmt.Sprintf(" · %s %s, db %s", doc.DB.Scanner, doc.DB.Version, doc.DB.BuiltAt.Format("2006-01-02"))
	}
	return counts
}

// cutVerdictText is the verdict clause of the gate line.
func cutVerdictText(v *cutVulnVerdict) string {
	doc := v.Doc
	refuses := doc.Gate.GradedAs == string(release.DeliveryEnforce)
	if !doc.Gate.Determined {
		what := "could not determine (" + string(doc.Gate.Verdict) + ")"
		if refuses {
			return what + " — a promotion is refused (" + reasonVulnGateUnscanned + ")"
		}
		return what
	}
	switch doc.Gate.Verdict {
	case vulnscan.VerdictBlock:
		what := describeBlocking(*doc, 3)
		if refuses {
			return "blocks: " + what + " — a promotion is refused (" + reasonVulnGateBlocked + ")"
		}
		return "would block: " + what + " " + wouldBlockNote(v.Declared, v.Grade)
	case vulnscan.VerdictWarn:
		return "warn: findings at or above warn_severity, none blocking"
	default:
		return string(doc.Gate.Verdict)
	}
}

// advisorySuffix says who decides for an env whose control plane scans its
// releases itself.
func advisorySuffix(v *cutVulnVerdict) string {
	if v.Hosted {
		return " (advisory: the env's control plane scans this SBOM and its verdict is the one a promotion meets)"
	}
	return ""
}

// describeBlocking names up to n blocking advisories with the package each is
// in and the version that fixes it.
func describeBlocking(doc vulnscan.Document, n int) string {
	var parts []string
	for _, id := range doc.Gate.Blocking {
		if len(parts) == n {
			break
		}
		parts = append(parts, describeAdvisory(doc, id))
	}
	s := strings.Join(parts, "; ")
	if extra := len(doc.Gate.Blocking) - len(parts); extra > 0 {
		s += fmt.Sprintf("; +%d more", extra)
	}
	return s
}

func describeAdvisory(doc vulnscan.Document, id string) string {
	for _, f := range doc.Findings {
		if f.ID != id {
			continue
		}
		s := id + " in " + f.Package.Name
		if f.Package.Version != "" {
			s += " " + f.Package.Version
		}
		if f.Fixable() && len(f.FixedIn) > 0 {
			s += " (fixed in " + strings.Join(f.FixedIn, ", ") + ")"
		}
		if f.KEV {
			s += " [KEV]"
		}
		return s
	}
	return id
}
