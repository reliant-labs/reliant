package securityreport

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/vulnscan"
)

// Schema names the document and its major version. Field names under it are
// stable: a change that would break a v1 reader is a v2, never an edit of v1.
const Schema = "forge.dev/security-report/v1"

// Kind is what a finding is about.
type Kind string

// The finding kinds.
const (
	KindVulnerability  Kind = "vulnerability"
	KindSecret         Kind = "secret"
	KindLicense        Kind = "license"
	KindUnpinnedAction Kind = "unpinned-action"
)

// Action is what a finding does to the verdict.
type Action string

// The actions, strongest first.
const (
	ActionBlock Action = "block"
	ActionWarn  Action = "warn"
	ActionInfo  Action = "info"
)

// Verdict is the report's outcome.
type Verdict string

// The verdicts.
const (
	// VerdictPass is every requested scanner ran and nothing blocks.
	VerdictPass Verdict = "pass"
	// VerdictFail is at least one finding blocks.
	VerdictFail Verdict = "fail"
	// VerdictIncomplete is nothing blocks, but a requested scanner did not
	// run: the tree is not proven clean.
	VerdictIncomplete Verdict = "incomplete"
)

// The exit codes, the vuln commands' own: 0 pass, 1 a blocking finding, 2
// could not determine.
const (
	ExitPass       = 0
	ExitFail       = 1
	ExitIncomplete = 2
)

// Status is what happened to one scanner.
type Status string

// The scanner statuses.
const (
	StatusRan     Status = "ran"
	StatusSkipped Status = "skipped" // not asked for (--skip)
	StatusNotRun  Status = "not_run" // asked for, and could not run
)

// Report is `forge security scan --json`.
type Report struct {
	// Schema is Schema.
	Schema string `json:"schema"`
	// Dir is the scanned tree as the caller named it.
	Dir string `json:"dir"`
	// GeneratedAt is when the report was assembled.
	GeneratedAt time.Time `json:"generated_at"`
	// Verdict is pass, fail or incomplete, and ExitCode the command's exit
	// status for it.
	Verdict  Verdict `json:"verdict"`
	ExitCode int     `json:"exit_code"`
	// Coverage says, per scanner, whether it ran and what it saw: the
	// ecosystems the SBOM found are what the vulnerability and license
	// judgements cover.
	Coverage Coverage `json:"coverage"`
	// Counts are the findings by kind and action.
	Counts map[Kind]map[Action]int `json:"counts"`
	// Findings are every finding, blocking first, then by kind and id.
	Findings []Finding `json:"findings"`
	// Vulnerabilities is the full vuln-list document the vulnerability
	// findings come from (gate, database, exemptions), absent when that
	// scan did not run.
	Vulnerabilities *vulnscan.Document `json:"vulnerabilities,omitempty"`
	// Notes are what the reader should know that is not a finding.
	Notes []string `json:"notes,omitempty"`
	// Upload is what --upload did with the tree's SBOM; absent without
	// --upload.
	Upload *Upload `json:"upload,omitempty"`
}

// The upload statuses.
const (
	// UploadOK: the control plane holds the SBOM as the ref's newest source
	// scan (Created false: it already did).
	UploadOK = "ok"
	// UploadRefused: the control plane, or the credential, declined it (no
	// sign-in or scope, or a control plane that does not take source SBOMs).
	UploadRefused = "refused"
	// UploadFailed: it could not be sent (no SBOM, no project name, a tree
	// with uncommitted changes, an unreachable control plane, an invalid
	// request).
	UploadFailed = "failed"
)

// Upload is the tree's SBOM recorded on a control plane as its project's
// source scan (`forge security scan --upload`, VulnerabilityService
// RecordSourceSBOM). It never changes Verdict; ExitCode becomes 4 (refused)
// or 2 (failed) only when the scan itself passed.
type Upload struct {
	Status   string `json:"status"`
	Endpoint string `json:"endpoint,omitempty"`
	Project  string `json:"project,omitempty"`
	// Ref is the branch scanned, and DefaultBranch whether it is the
	// repository's default branch: only a default-branch scan becomes the
	// project's current one, which the portfolio shows and the daily rescan
	// keeps fresh.
	Ref           string `json:"ref,omitempty"`
	DefaultBranch bool   `json:"default_branch"`
	Commit        string `json:"commit,omitempty"`
	// Digest is the SBOM's, as the control plane derived it.
	Digest  string `json:"digest,omitempty"`
	Created bool   `json:"created"`
	// ScanState is the control plane's scan of it, PENDING at first.
	ScanState string `json:"scan_state,omitempty"`
	// Error says why, when Status is not ok.
	Error string `json:"error,omitempty"`
}

// Coverage is each scanner's status and what it covered.
type Coverage struct {
	SBOM            SBOMCoverage    `json:"sbom"`
	Vulnerabilities ScannerCoverage `json:"vulnerabilities"`
	Secrets         SecretsCoverage `json:"secrets"`
	Licenses        LicenseCoverage `json:"licenses"`
	Actions         ActionsCoverage `json:"actions"`
}

// ScannerCoverage is one scanner's status, and why it did not run.
type ScannerCoverage struct {
	Status Status `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// SBOMCoverage is the SBOM every other judgement but secrets reads.
type SBOMCoverage struct {
	ScannerCoverage
	// Tool is the generator ("syft v1.57.2").
	Tool string `json:"tool,omitempty"`
	// Packages is the number of packages, and Ecosystems the count per
	// package type syft assigned (go-module, npm, python, swift,
	// github-action, ...).
	Packages   int            `json:"packages"`
	Ecosystems map[string]int `json:"ecosystems"`
}

// SecretsCoverage is the gitleaks scan.
type SecretsCoverage struct {
	ScannerCoverage
	// Tool is the scanner ("gitleaks v8.18.4").
	Tool string `json:"tool,omitempty"`
	// Scope is "files" (the tree as it is on disk) or "history" (every
	// commit of the checkout).
	Scope string `json:"scope,omitempty"`
}

// LicenseCoverage is the license judgement.
type LicenseCoverage struct {
	ScannerCoverage
	// Policy is "allowlist" (forge.yaml ci.license.allowed, or a license
	// gate's allow), "denylist" (a license gate's deny alone) or "default"
	// (forbidden licenses block, restricted ones warn).
	Policy string `json:"policy,omitempty"`
	// Known is the packages with a license the SBOM records, and Unknown
	// those with none: a lockfile rarely carries one, so an unknown
	// license is not judged, and is counted here instead.
	Known   int `json:"known"`
	Unknown int `json:"unknown"`
	// Licenses counts the packages per license as the SBOM names it.
	Licenses map[string]int `json:"licenses"`
}

// ActionsCoverage is the GitHub Actions pin check.
type ActionsCoverage struct {
	ScannerCoverage
	// References is every `uses:` reference the SBOM found, and Pinned the
	// ones pinned to a full commit SHA.
	References int `json:"references"`
	Pinned     int `json:"pinned"`
}

// Finding is one thing to fix.
type Finding struct {
	Kind     Kind   `json:"kind"`
	Action   Action `json:"action"`
	Severity string `json:"severity"`
	// ID is the advisory (vulnerability), the gitleaks rule and fingerprint
	// (secret), the license (license), or the action reference
	// (unpinned-action).
	ID string `json:"id"`
	// Summary is one line a person reads.
	Summary string `json:"summary"`
	// Package is the dependency a vulnerability, license or action finding
	// is about.
	Package *Package `json:"package,omitempty"`
	// Locations are the files (relative to the tree, as the scanner names
	// them) and, for a secret, the line.
	Locations []string `json:"locations,omitempty"`
	// FixedIn are the versions that fix a vulnerability.
	FixedIn []string `json:"fixed_in,omitempty"`
	// URL is the advisory's page.
	URL string `json:"url,omitempty"`
	// Suggested are the fixes, the first the one to try first. Never empty.
	Suggested []Suggestion `json:"suggested"`
}

// Package is a dependency as the SBOM names it.
type Package struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	PURL    string `json:"purl,omitempty"`
	// Type is syft's package type (go-module, npm, python, swift,
	// github-action, ...).
	Type string `json:"type,omitempty"`
}

// Suggestion is one fix: a command to run when there is one, and the text
// saying what it does or what to do by hand.
type Suggestion struct {
	Command string `json:"command,omitempty"`
	Text    string `json:"text"`
}

// Finalize sorts the findings, counts them, and sets the verdict and exit
// code from the findings and the coverage.
func (r *Report) Finalize() {
	if r.Findings == nil {
		r.Findings = []Finding{}
	}
	rank := map[Action]int{ActionBlock: 0, ActionWarn: 1, ActionInfo: 2}
	kindRank := map[Kind]int{KindSecret: 0, KindVulnerability: 1, KindLicense: 2, KindUnpinnedAction: 3}
	sort.SliceStable(r.Findings, func(i, j int) bool {
		a, b := r.Findings[i], r.Findings[j]
		if rank[a.Action] != rank[b.Action] {
			return rank[a.Action] < rank[b.Action]
		}
		if kindRank[a.Kind] != kindRank[b.Kind] {
			return kindRank[a.Kind] < kindRank[b.Kind]
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return strings.Join(a.Locations, ",") < strings.Join(b.Locations, ",")
	})
	r.Counts = map[Kind]map[Action]int{}
	blocking := false
	for _, f := range r.Findings {
		if r.Counts[f.Kind] == nil {
			r.Counts[f.Kind] = map[Action]int{}
		}
		r.Counts[f.Kind][f.Action]++
		blocking = blocking || f.Action == ActionBlock
	}
	switch {
	case blocking:
		r.Verdict, r.ExitCode = VerdictFail, ExitFail
	case len(r.NotRun()) > 0:
		r.Verdict, r.ExitCode = VerdictIncomplete, ExitIncomplete
	default:
		r.Verdict, r.ExitCode = VerdictPass, ExitPass
	}
}

// NotRun names each scanner that was asked for and could not run, with why.
func (r *Report) NotRun() []string {
	var out []string
	for _, s := range []struct {
		name string
		c    ScannerCoverage
	}{
		{"sbom", r.Coverage.SBOM.ScannerCoverage},
		{"vulnerabilities", r.Coverage.Vulnerabilities},
		{"secrets", r.Coverage.Secrets.ScannerCoverage},
		{"licenses", r.Coverage.Licenses.ScannerCoverage},
		{"actions", r.Coverage.Actions.ScannerCoverage},
	} {
		if s.c.Status == StatusNotRun {
			out = append(out, fmt.Sprintf("%s (%s)", s.name, s.c.Reason))
		}
	}
	return out
}
