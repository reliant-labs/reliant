package securityreport

import (
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/vulnscan"
)

// sampleSBOM is syft 1.57.2's CycloneDX for a tree holding a requirements
// file, a SwiftPM Package.resolved, a deno.lock and one workflow, cut to the
// fields this package reads, plus licenses on two packages.
const sampleSBOM = `{
  "bomFormat": "CycloneDX", "specVersion": "1.6",
  "components": [
    {"type": "library", "name": "requests", "version": "2.19.0", "purl": "pkg:pypi/requests@2.19.0",
     "licenses": [{"license": {"name": "Apache 2.0"}}],
     "properties": [{"name": "syft:package:type", "value": "python"}, {"name": "syft:location:0:path", "value": "/requirements.txt"}]},
    {"type": "library", "name": "swift-nio", "version": "2.29.0", "purl": "pkg:swift/github.com/apple/swift-nio@2.29.0",
     "licenses": [{"expression": "MIT OR GPL-3.0-only"}],
     "properties": [{"name": "syft:package:type", "value": "swift"}, {"name": "syft:location:0:path", "value": "/ios/Package.resolved"}]},
    {"type": "library", "name": "lodash", "version": "4.17.20", "purl": "pkg:npm/lodash@4.17.20",
     "properties": [{"name": "syft:package:type", "value": "npm"}, {"name": "syft:location:0:path", "value": "/edge/deno.lock"}]},
    {"type": "library", "name": "tj-actions/changed-files", "version": "v35", "purl": "pkg:github/tj-actions/changed-files@v35",
     "properties": [{"name": "syft:package:type", "value": "github-action"}, {"name": "syft:location:0:path", "value": "/.github/workflows/ci.yml"}]},
    {"type": "library", "name": "actions/setup-node", "version": "60edb5dd545a775178f52524783378180af0d1f8",
     "properties": [{"name": "syft:package:type", "value": "github-action"}, {"name": "syft:location:0:path", "value": "/.github/workflows/ci.yml"}]},
    {"type": "library", "name": "acme/infra/.github/workflows/deploy.yml", "version": "main",
     "properties": [{"name": "syft:package:type", "value": "github-action-workflow"}, {"name": "syft:location:0:path", "value": "/.github/workflows/ci.yml"}]},
    {"type": "file", "name": "/requirements.txt"}
  ]
}`

func mustParse(t *testing.T) []Component {
	t.Helper()
	cs, err := ParseCycloneDX([]byte(sampleSBOM))
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

func TestParseCycloneDXReadsPackagesTypesLocationsAndLicenses(t *testing.T) {
	cs := mustParse(t)
	if len(cs) != 6 {
		t.Fatalf("got %d components, want the 6 packages (the file component left out)", len(cs))
	}
	if c := cs[1]; c.Type != "swift" || c.Licenses[0] != "MIT OR GPL-3.0-only" || c.Locations[0] != "/ios/Package.resolved" {
		t.Errorf("swift component read as %+v", c)
	}
	cov := SBOMCoverageOf(cs, "syft v1.57.2")
	if cov.Packages != 6 || cov.Ecosystems["github-action"] != 2 || cov.Ecosystems["python"] != 1 {
		t.Errorf("coverage %+v", cov)
	}
	if _, err := ParseCycloneDX([]byte(`{"spdxVersion":"SPDX-2.3"}`)); err == nil {
		t.Error("an SPDX document was read as CycloneDX")
	}
}

func TestActionFindingsWarnOnEveryRefButACommit(t *testing.T) {
	findings, cov := ActionFindings(mustParse(t))
	if cov.References != 3 || cov.Pinned != 1 {
		t.Fatalf("coverage %+v", cov)
	}
	if len(findings) != 2 {
		t.Fatalf("findings %+v", findings)
	}
	tj := findings[0]
	if tj.ID != "tj-actions/changed-files@v35" || tj.Action != ActionWarn || tj.Severity != "medium" ||
		tj.Suggested[0].Command != "git ls-remote https://github.com/tj-actions/changed-files v35" {
		t.Errorf("tj-actions finding %+v", tj)
	}
	// A reusable workflow's repository is its first two segments.
	if wf := findings[1]; wf.Suggested[0].Command != "git ls-remote https://github.com/acme/infra main" {
		t.Errorf("reusable workflow finding %+v", wf)
	}
}

func TestLicenseDefaultPolicy(t *testing.T) {
	for _, tc := range []struct {
		expr string
		want Action
	}{
		{"MIT", ""},
		{"Apache 2.0", ""}, // free text, not forbidden by name
		{"AGPL-3.0-or-later", ActionBlock},
		{"GPL-2.0-only", ActionWarn},
		{"MIT OR GPL-3.0-only", ""}, // choose MIT
		{"MIT AND LGPL-2.1", ActionWarn},
		{"(MIT OR AGPL-3.0) AND BSD-3-Clause", ""},
		{"GPL-2.0 WITH Classpath-exception-2.0", ActionWarn},
	} {
		if got, _ := judgeLicense(tc.expr, nil, nil); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.expr, got, tc.want)
		}
	}
}

func TestLicenseAllowlistAndExceptions(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	cs := mustParse(t)
	policy := LicensePolicy{Allowed: []string{"Apache-2.0"}}
	findings, cov, _ := LicenseFindings(cs, policy, now)
	if cov.Policy != "allowlist" || cov.Known != 2 || cov.Unknown != 1 {
		t.Fatalf("coverage %+v (actions are not counted)", cov)
	}
	got := map[string]Action{}
	for _, f := range findings {
		got[f.Package.Name] = f.Action
	}
	// "Apache 2.0" is not the SPDX id: it cannot be judged, so it warns.
	if got["requests"] != ActionWarn || got["swift-nio"] != ActionBlock {
		t.Fatalf("allowlist findings %v", got)
	}

	policy.Exceptions = []LicenseException{
		{Package: "pkg:swift/github.com/apple/", Reason: "MIT chosen", Expires: time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)},
		{Package: "requests", Reason: "Apache-2.0 in fact"},
	}
	if findings, _, notes := LicenseFindings(cs, policy, now); len(findings) != 0 || len(notes) != 0 {
		t.Fatalf("live exceptions (one through today) did not exempt: %+v %v", findings, notes)
	}
	findings, _, notes := LicenseFindings(cs, policy, now.Add(24*time.Hour))
	if len(findings) != 1 || findings[0].Package.Name != "swift-nio" || len(notes) != 1 || !strings.Contains(findings[0].Summary, "expired on 2026-12-11") {
		t.Fatalf("an expired exception still exempted: %+v %v", findings, notes)
	}
}

func TestSecretFindingsBlockAndNameNoSecret(t *testing.T) {
	report := `[{"RuleID":"github-pat","Description":"GitHub PAT","File":"config.env","StartLine":3,"Secret":"REDACTED","Match":"REDACTED","Fingerprint":"config.env:github-pat:3"},
	            {"RuleID":"aws-access-token","File":"/src/app/.env","StartLine":1,"Commit":"0123456789abcdef0123","Fingerprint":"0123456789abcdef0123:.env:aws-access-token:1"}]`
	findings, err := SecretFindings([]byte(report), "/src/app")
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 2 || findings[0].Action != ActionBlock || findings[0].Locations[0] != "config.env:3" {
		t.Fatalf("findings %+v", findings)
	}
	if findings[1].Locations[0] != ".env:1" || !strings.Contains(findings[1].Summary, "commit 0123456789ab") {
		t.Errorf("history finding %+v", findings[1])
	}
	for _, f := range findings {
		if strings.Contains(f.Summary+f.ID, "REDACTED") {
			t.Errorf("a finding carries the matched text: %+v", f)
		}
		if !strings.Contains(f.Suggested[1].Text, f.ID) {
			t.Errorf("the ignore suggestion does not name the fingerprint: %+v", f.Suggested)
		}
	}
	if fs, err := SecretFindings(nil, ""); err != nil || len(fs) != 0 {
		t.Errorf("an empty report: %v %v", fs, err)
	}
}

func vulnDoc() vulnscan.Document {
	fixed := vulnscan.Finding{ID: "GHSA-x84v-xcm2-53pg", Severity: "high", FixState: vulnscan.FixStateFixed, FixedIn: []string{"2.20.0"},
		Package: vulnscan.Package{Name: "requests", Version: "2.19.0", Type: "python"}, Locations: []string{"/requirements.txt"}}
	swift := vulnscan.Finding{ID: "GHSA-r3rc-9hpw-54v9", Severity: "critical", FixState: vulnscan.FixStateFixed, FixedIn: []string{"2.100.0"},
		Package: vulnscan.Package{Name: "swift-nio", Version: "2.29.0", Type: "swift"}, Locations: []string{"/ios/Package.resolved"}}
	nofix := vulnscan.Finding{ID: "CVE-2026-0001", Severity: "medium", FixState: "not-fixed",
		Package: vulnscan.Package{Name: "left-pad", Version: "1.0.0", Type: "npm"}}
	return vulnscan.Document{Findings: []vulnscan.DocumentFinding{
		{Finding: fixed, Action: vulnscan.ActionWarn},
		{Finding: swift, Action: vulnscan.ActionBlock},
		{Finding: nofix, Action: vulnscan.ActionNone},
	}}
}

func TestVulnFindingsSuggestThePatchOnlyWhereThePlanRoutesIt(t *testing.T) {
	route := func(id string, _ vulnscan.Package) (bool, string) {
		if id == "GHSA-x84v-xcm2-53pg" {
			return true, ""
		}
		return false, "no patcher for swift packages"
	}
	findings := VulnFindings(vulnDoc(), "./my app", route)
	if len(findings) != 3 {
		t.Fatalf("findings %+v", findings)
	}
	if f := findings[0]; f.Suggested[0].Command != "forge vuln patch './my app' GHSA-x84v-xcm2-53pg --verify" {
		t.Errorf("routable finding suggests %+v", f.Suggested)
	}
	if f := findings[1]; f.Action != ActionBlock || f.Suggested[0].Command != "" ||
		f.Suggested[0].Text != "bump swift-nio from 2.29.0 to 2.100.0 in /ios/Package.resolved (forge vuln patch: no patcher for swift packages)" {
		t.Errorf("unroutable finding suggests %+v", f.Suggested)
	}
	if f := findings[2]; f.Action != ActionInfo || !strings.Contains(f.Suggested[0].Text, "no fixed version of left-pad (fix state: not-fixed)") {
		t.Errorf("unfixable finding %+v", f)
	}
}

func TestFinalizeVerdicts(t *testing.T) {
	ran := ScannerCoverage{Status: StatusRan}
	base := func() *Report {
		r := &Report{}
		r.Coverage.SBOM.ScannerCoverage = ran
		r.Coverage.Vulnerabilities = ran
		r.Coverage.Secrets.ScannerCoverage = ran
		r.Coverage.Licenses.ScannerCoverage = ran
		r.Coverage.Actions.ScannerCoverage = ScannerCoverage{Status: StatusSkipped, Reason: "--skip"}
		return r
	}
	r := base()
	r.Findings = []Finding{{Kind: KindUnpinnedAction, Action: ActionWarn}}
	r.Finalize()
	if r.Verdict != VerdictPass || r.ExitCode != ExitPass {
		t.Errorf("warnings only, a skip asked for: %s %d", r.Verdict, r.ExitCode)
	}
	r = base()
	r.Coverage.Secrets.ScannerCoverage = ScannerCoverage{Status: StatusNotRun, Reason: "no gitleaks"}
	r.Finalize()
	if r.Verdict != VerdictIncomplete || r.ExitCode != ExitIncomplete || r.NotRun()[0] != "secrets (no gitleaks)" {
		t.Errorf("a scanner that could not run: %s %d %v", r.Verdict, r.ExitCode, r.NotRun())
	}
	r.Findings = []Finding{{Kind: KindLicense, Action: ActionWarn, ID: "b"}, {Kind: KindVulnerability, Action: ActionBlock, ID: "a"}}
	r.Finalize()
	if r.Verdict != VerdictFail || r.Findings[0].Action != ActionBlock || r.Counts[KindLicense][ActionWarn] != 1 {
		t.Errorf("a blocking finding: %s %+v %v", r.Verdict, r.Findings, r.Counts)
	}
}

func TestLicenseCombinedAllowDenyChoices(t *testing.T) {
	allowed, denied := licenseSet("MIT"), licenseSet("MIT")
	if got, _ := judgeLicense("MIT OR AGPL-3.0", allowed, denied); got != ActionBlock {
		t.Fatalf("disjoint choices passed: %q", got)
	}
	if got, _ := judgeLicense("MIT OR AGPL-3.0 OR Apache-2.0", licenseSet("AGPL-3.0", "Apache-2.0"), denied); got != "" {
		t.Fatalf("acceptable choice refused: %q", got)
	}
}

func TestLicenseMultipleCycloneDXEntries(t *testing.T) {
	components, err := ParseCycloneDX([]byte(`{"bomFormat":"CycloneDX","specVersion":"1.6","components":[{"type":"library","name":"example","licenses":[{"expression":"MIT OR Apache-2.0"},{"license":{"id":"AGPL-3.0"}}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	findings, _, _ := LicenseFindings(components, LicensePolicy{}, time.Now())
	if len(findings) != 1 || findings[0].Action != ActionBlock {
		t.Fatalf("required forbidden license bypassed: %+v", findings)
	}
}

func TestLicenseDenylist(t *testing.T) {
	denied := map[string]bool{"agpl-3.0": true}
	for _, tc := range []struct {
		expr string
		want Action
	}{
		{"AGPL-3.0-only", ActionBlock},
		{"MIT OR AGPL-3.0", ""},
		{"GPL-2.0", ""}, // a deny list replaces the default categories
	} {
		if got, _ := judgeLicense(tc.expr, nil, denied); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.expr, got, tc.want)
		}
	}
	// deny wins over allow.
	if got, _ := judgeLicense("AGPL-3.0", map[string]bool{"agpl-3.0": true, "mit": true}, denied); got != ActionBlock {
		t.Errorf("an allowed and denied license: %q", got)
	}
}
