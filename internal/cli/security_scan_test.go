package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/securityreport"
	"github.com/reliant-labs/forge/internal/vulnscan"
)

// securityHarness is the vuln harness (fake grype and database) plus a fake
// syft and gitleaks.
type securityHarness struct {
	*vulnHarness
	deps        securityScanDeps
	syftEnv     []string
	gitleaksArg []string
	leaks       string // the gitleaks JSON report; "" is none found
	noGitleaks  bool
}

func newSecurityHarness(t *testing.T) *securityHarness {
	t.Helper()
	h := &securityHarness{vulnHarness: newVulnHarness(t)}
	putVulnDBFile(t, h.vulnHarness)
	h.deps = securityScanDeps{
		vuln: h.vulnHarness.deps,
		syft: func(_ context.Context, bin string, args, env []string) ([]byte, error) {
			if bin != "/fake/syft" || args[0] != "scan" || !strings.HasPrefix(args[1], "dir:") {
				t.Errorf("unexpected syft %s %v", bin, args)
			}
			h.syftEnv = env
			return []byte(`{"bomFormat":"CycloneDX","specVersion":"1.6","components":[
				{"type":"library","name":"zlib","version":"1.2.13","licenses":[{"license":{"id":"Zlib"}}],"properties":[{"name":"syft:package:type","value":"deb"}]},
				{"type":"library","name":"actions/checkout","version":"v4","properties":[{"name":"syft:package:type","value":"github-action"},{"name":"syft:location:0:path","value":"/.github/workflows/ci.yml"}]}]}`), nil
		},
		gitleaks: func(context.Context, string, io.Writer) (string, error) {
			if h.noGitleaks {
				return "", errors.New("go: command not found")
			}
			return "/fake/gitleaks", nil
		},
		runGitleaks: func(_ context.Context, _ string, argv []string, _ io.Writer) (int, error) {
			h.gitleaksArg = argv
			if h.leaks == "" {
				return 0, nil
			}
			for i, a := range argv {
				if a == "--report-path" {
					if err := os.WriteFile(argv[i+1], []byte(h.leaks), 0o600); err != nil {
						return -1, err
					}
				}
			}
			return gitleaksLeakExit, nil
		},
		patchRoute: func(context.Context, string, []vulnscan.Finding) securityreport.PatchRoute {
			return func(string, vulnscan.Package) (bool, string) { return false, "no patcher for deb packages" }
		},
		isGitWorkTree: func(string) bool { return false },
	}
	return h
}

func (h *securityHarness) scan(t *testing.T, dir string, opts securityScanOptions) (securityreport.Report, int) {
	t.Helper()
	opts.asJSON = true
	var out, errOut bytes.Buffer
	err := runSecurityScan(context.Background(), &out, &errOut, h.deps, dir, opts)
	code := 0
	var ec *exitCodeError
	switch {
	case errors.As(err, &ec):
		code = ec.code
	case err != nil:
		t.Fatalf("unexpected error: %v\n%s", err, errOut.String())
	}
	var rep securityreport.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("not a report: %v\n%s", err, out.String())
	}
	return rep, code
}

func TestSecurityScanReportsEveryScannerInOneDocument(t *testing.T) {
	h := newSecurityHarness(t)
	h.leaks = `[{"RuleID":"github-pat","File":"config.env","StartLine":3,"Fingerprint":"config.env:github-pat:3"}]`
	rep, code := h.scan(t, t.TempDir(), securityScanOptions{})
	if rep.Schema != securityreport.Schema || rep.Verdict != securityreport.VerdictFail || code != exitWrong {
		t.Fatalf("verdict %s, exit %d", rep.Verdict, code)
	}
	kinds := map[securityreport.Kind]int{}
	for _, f := range rep.Findings {
		kinds[f.Kind]++
		if len(f.Suggested) == 0 {
			t.Errorf("finding without a suggested fix: %+v", f)
		}
	}
	if kinds[securityreport.KindSecret] != 1 || kinds[securityreport.KindVulnerability] == 0 || kinds[securityreport.KindUnpinnedAction] != 1 {
		t.Errorf("findings by kind %v", kinds)
	}
	if rep.Vulnerabilities == nil || rep.Vulnerabilities.Schema != vulnscan.DocumentSchema {
		t.Errorf("the vuln-list document is not embedded: %+v", rep.Vulnerabilities)
	}
	if rep.Coverage.Licenses.Known != 1 || rep.Coverage.SBOM.Ecosystems["github-action"] != 1 {
		t.Errorf("coverage %+v", rep.Coverage)
	}
	// A file scan by default, run from the tree so fingerprints are relative.
	if !strings.Contains(strings.Join(h.gitleaksArg, " "), "--source . ") || !strings.Contains(strings.Join(h.gitleaksArg, " "), "--no-git") {
		t.Errorf("gitleaks argv %v", h.gitleaksArg)
	}
	// Licenses from the local module cache always; the registries only on request.
	if strings.Join(h.syftEnv, " ") != "SYFT_GOLANG_SEARCH_LOCAL_MOD_CACHE_LICENSES=true" {
		t.Errorf("syft env %v", h.syftEnv)
	}
}

// A scanner that cannot run makes the report incomplete (exit 2), never a
// pass; one the caller skipped does not.
func TestSecurityScanIsIncompleteWhenAScannerCannotRun(t *testing.T) {
	h := newSecurityHarness(t)
	h.noGitleaks = true
	rep, code := h.scan(t, t.TempDir(), securityScanOptions{skip: []string{"vulnerabilities"}})
	if rep.Verdict != securityreport.VerdictIncomplete || code != exitUndetermined {
		t.Fatalf("verdict %s, exit %d", rep.Verdict, code)
	}
	if rep.Coverage.Secrets.Status != securityreport.StatusNotRun || !strings.Contains(rep.Coverage.Secrets.Reason, "go: command not found") {
		t.Errorf("secrets coverage %+v", rep.Coverage.Secrets)
	}
	rep, code = h.scan(t, t.TempDir(), securityScanOptions{skip: []string{"vulnerabilities", "secrets"}})
	if rep.Verdict != securityreport.VerdictPass || code != 0 || rep.Coverage.Vulnerabilities.Status != securityreport.StatusSkipped {
		t.Fatalf("skipped scanners: verdict %s, exit %d, %+v", rep.Verdict, code, rep.Coverage)
	}
	if h.scans != 0 {
		t.Errorf("grype ran %d times with vulnerabilities skipped", h.scans)
	}
}

func TestSecurityScanHistoryNeedsAGitCheckout(t *testing.T) {
	h := newSecurityHarness(t)
	rep, code := h.scan(t, t.TempDir(), securityScanOptions{history: true, skip: []string{"vulnerabilities", "licenses", "actions"}})
	if code != exitUndetermined || !strings.Contains(rep.Coverage.Secrets.Reason, "needs a git checkout") {
		t.Fatalf("exit %d, %+v", code, rep.Coverage.Secrets)
	}
	h.deps.isGitWorkTree = func(string) bool { return true }
	rep, code = h.scan(t, t.TempDir(), securityScanOptions{history: true, skip: []string{"vulnerabilities", "licenses", "actions"}})
	if code != 0 || rep.Coverage.Secrets.Scope != "history" || strings.Contains(strings.Join(h.gitleaksArg, " "), "--no-git") {
		t.Fatalf("exit %d, %+v, argv %v", code, rep.Coverage.Secrets, h.gitleaksArg)
	}
}

// forge.yaml in the tree supplies the license policy: an allowlist that
// does not name the license blocks.
func TestSecurityScanReadsTheProjectsLicensePolicy(t *testing.T) {
	h := newSecurityHarness(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "forge.yaml"), []byte("name: demo\nci:\n  license:\n    allowed: [MIT]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, code := h.scan(t, dir, securityScanOptions{skip: []string{"vulnerabilities", "secrets"}})
	if code != exitWrong || rep.Coverage.Licenses.Policy != "allowlist" || rep.Findings[0].Kind != securityreport.KindLicense || rep.Findings[0].ID != "Zlib" {
		t.Fatalf("exit %d, %+v, %+v", code, rep.Coverage.Licenses, rep.Findings)
	}
}

func TestSecurityScanInvalidPolicyIsIncomplete(t *testing.T) {
	for _, policy := range []string{
		"name: demo\nci:\n  license:\n    allowed: [MIT]\n    exceptions:\n      - module: zlib\n",
		"name: [\n",
	} {
		h := newSecurityHarness(t)
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "forge.yaml"), []byte(policy), 0o644); err != nil {
			t.Fatal(err)
		}
		rep, code := h.scan(t, dir, securityScanOptions{skip: []string{"actions", "secrets"}})
		if code != exitUndetermined || rep.Verdict != securityreport.VerdictIncomplete || rep.Coverage.Licenses.Status != securityreport.StatusNotRun || rep.Coverage.Vulnerabilities.Status != securityreport.StatusNotRun {
			t.Fatalf("exit %d, %+v", code, rep)
		}
		if h.scans != 0 {
			t.Fatal("vulnerability scan ran without its policy")
		}
	}
}

func TestSecurityScanLoadsPackageLicenseExceptions(t *testing.T) {
	for _, selector := range []string{"lodash", "@scope/lodash", "pkg:npm/lodash", "pkg:npm/%40scope/lodash"} {
		t.Run(selector, func(t *testing.T) {
			h := newSecurityHarness(t)
			name, purl := "lodash", "pkg:npm/lodash@1.0.0"
			if strings.Contains(selector, "scope") {
				name, purl = "@scope/lodash", "pkg:npm/%40scope/lodash@1.0.0"
			}
			h.deps.syft = func(context.Context, string, []string, []string) ([]byte, error) {
				return json.Marshal(map[string]any{"bomFormat": "CycloneDX", "specVersion": "1.6", "components": []map[string]any{
					{"type": "library", "name": name, "purl": purl, "licenses": []any{map[string]any{"license": map[string]string{"id": "Zlib"}}}},
					{"type": "library", "name": "other", "licenses": []any{map[string]any{"license": map[string]string{"id": "Zlib"}}}},
				}})
			}
			dir := t.TempDir()
			policy := "name: demo\nci:\n  license:\n    allowed: [MIT]\n    exceptions:\n      - module: " + selector + "\n        reason: accepted terms\n"
			// YAML requires a scoped name's leading @ to be quoted.
			policy = strings.ReplaceAll(policy, "module: @scope/lodash", "module: \"@scope/lodash\"")
			if err := os.WriteFile(filepath.Join(dir, "forge.yaml"), []byte(policy), 0o644); err != nil {
				t.Fatal(err)
			}
			rep, code := h.scan(t, dir, securityScanOptions{skip: []string{"vulnerabilities", "secrets", "actions"}})
			if code != exitWrong || rep.Coverage.Licenses.Policy != "allowlist" {
				t.Fatalf("exit %d, %+v", code, rep)
			}
			exempt, blocked := true, false
			for _, f := range rep.Findings {
				if f.Kind == securityreport.KindLicense {
					if f.Package.Name == name {
						exempt = false
					}
					if f.Package.Name == "other" {
						blocked = f.Action == securityreport.ActionBlock
					}
				}
			}
			if !exempt || !blocked {
				t.Fatalf("exception or allowlist lost: %+v", rep.Findings)
			}
		})
	}
}

func TestSecurityScanRefusesAnUnknownSkip(t *testing.T) {
	h := newSecurityHarness(t)
	err := runSecurityScan(context.Background(), io.Discard, io.Discard, h.deps, t.TempDir(), securityScanOptions{skip: []string{"sast"}})
	if err == nil || !strings.Contains(err.Error(), "expected one of vulnerabilities, secrets, licenses, actions") {
		t.Fatalf("%v", err)
	}
}

func TestPatchDirArg(t *testing.T) {
	for in, want := range map[string]string{".": ".", "web": "./web", "./web": "./web", "/abs/tree": "/abs/tree"} {
		if got := patchDirArg(in); got != want {
			t.Errorf("patchDirArg(%q) = %q, want %q", in, got, want)
		}
	}
}
