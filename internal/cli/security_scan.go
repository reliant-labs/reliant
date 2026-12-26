package cli

// `forge security scan [dir]`: every supply-chain check forge already runs,
// over any source tree, in one report (forge.dev/security-report/v1). It needs
// no forge project: a repository in any language gets its SBOM (syft), the
// known vulnerabilities in it (grype, the shared database `forge vuln` uses),
// committed secrets (gitleaks), its dependencies' licenses and its GitHub
// Actions pins, each finding with a suggested fix. A forge.yaml in the tree,
// when there is one, supplies the exemptions and the license policy the gate
// rows already read (ci.vuln_scan.exemptions, ci.license).
//
// The tools are the ones forge pins and the judgements are the existing ones:
// the vuln_gate default rule, the license categories of go-licenses, the
// gitleaks rules. Assembly is internal/securityreport; this file runs the
// tools.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cigate"
	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/securityreport"
	"github.com/reliant-labs/forge/internal/toolfetch"
	"github.com/reliant-labs/forge/internal/vulnpatch"
	"github.com/reliant-labs/forge/internal/vulnscan"
	"github.com/reliant-labs/forge/pkg/release"
)

// The scanners --skip names.
const (
	securityScanVulns    = "vulnerabilities"
	securityScanSecrets  = "secrets"
	securityScanLicenses = "licenses"
	securityScanActions  = "actions"
)

var securityScanners = []string{securityScanVulns, securityScanSecrets, securityScanLicenses, securityScanActions}

type securityScanOptions struct {
	asJSON         bool
	history        bool
	remoteLicenses bool
	skip           []string
	// upload, and what it names (security_scan_upload.go).
	upload securityUploadOptions
}

// securityScanDeps are the seams the scan uses; tests replace them.
type securityScanDeps struct {
	vuln vulnDeps
	// syft runs syft with extra environment and returns its stdout.
	syft func(ctx context.Context, bin string, args, env []string) ([]byte, error)
	// gitleaks resolves the pinned gitleaks binary for the tree at root.
	gitleaks func(ctx context.Context, root string, note io.Writer) (string, error)
	// runGitleaks runs gitleaks and returns its exit status; err is set
	// only when it could not be started.
	runGitleaks func(ctx context.Context, dir string, argv []string, stderr io.Writer) (int, error)
	// patchRoute plans `forge vuln patch` over the findings, read-only.
	patchRoute func(ctx context.Context, dir string, findings []vulnscan.Finding) securityreport.PatchRoute
	// isGitWorkTree reports whether dir is inside a git work tree.
	isGitWorkTree func(dir string) bool
	// git runs git in dir and returns its trimmed stdout (--upload reads
	// the branch, the commit and whether the tree is clean).
	git func(ctx context.Context, dir string, args ...string) (string, error)
}

func defaultSecurityScanDeps() securityScanDeps {
	return securityScanDeps{
		vuln: defaultVulnDeps(),
		syft: func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
			var out, errOut bytes.Buffer
			cmd := exec.CommandContext(ctx, bin, args...) //nolint:gosec // forge's pinned, sha256-verified syft
			cmd.Env = append(os.Environ(), env...)
			cmd.Stdout, cmd.Stderr = &out, &errOut
			if err := cmd.Run(); err != nil {
				return nil, fmt.Errorf("%w: %s", err, lastLine(errOut.String(), "syft failed"))
			}
			return out.Bytes(), nil
		},
		gitleaks: func(ctx context.Context, root string, note io.Writer) (string, error) {
			dir, err := cigate.NewResolver(root, note).Ensure(ctx, cigate.Gitleaks)
			if err != nil {
				return "", err
			}
			if dir == "" {
				return "gitleaks", nil
			}
			bin := filepath.Join(dir, "gitleaks")
			if runtime.GOOS == "windows" {
				bin += ".exe"
			}
			return bin, nil
		},
		runGitleaks: func(ctx context.Context, dir string, argv []string, stderr io.Writer) (int, error) {
			c := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // forge's pinned gitleaks
			c.Dir = dir
			c.Stdout, c.Stderr = io.Discard, stderr
			err := c.Run()
			var exit *exec.ExitError
			switch {
			case err == nil:
				return 0, nil
			case errors.As(err, &exit):
				return exit.ExitCode(), nil
			}
			return -1, err
		},
		patchRoute:    planPatchRoute,
		isGitWorkTree: isGitWorkTree,
		git:           testGitLine,
	}
}

func newSecurityCmd() *cobra.Command {
	cmd := cmdutil.StrictGroup(&cobra.Command{
		Use:   "security",
		Short: "Scan any source tree for vulnerabilities, committed secrets, licenses and unpinned actions",
		Long: `Supply-chain checks for any repository, forge project or not. ` + "`forge security scan`" + `
runs them all and prints one report; ` + "`forge vuln`" + ` is the vulnerability noun of a forge
project's releases and envs.`,
	})
	cmd.AddCommand(newSecurityScanCmd(defaultSecurityScanDeps()))
	return cmd
}

func newSecurityScanCmd(deps securityScanDeps) *cobra.Command {
	var opts securityScanOptions
	cmd := &cobra.Command{
		Use:   "scan [dir]",
		Short: "SBOM, vulnerabilities, secrets, licenses and GitHub Actions pins of a source tree, in one report",
		Long: `Scan a source tree — any repository, in any language, forge project or not — with
the tools forge pins, and print one report with a suggested fix per finding:

  sbom             syft describes every package of every manifest and lockfile it
                   reads: Go, npm/pnpm/yarn, Deno (deno.lock), PyPI (requirements,
                   poetry, uv, Pipfile), SwiftPM, CocoaPods, Gradle/Maven, Cargo,
                   gems, Composer, NuGet, GitHub Actions workflows, and more.
                   node_modules, .git and .forge are left out.
  vulnerabilities  grype over that SBOM, against this machine's shared database
                   (refreshed first when older than a day; the first download is
                   ~200 MB), judged by the default vuln_gate: block KEV-listed and
                   fixable critical advisories, warn at high.
  secrets          gitleaks over the files of the tree (--history: every commit).
                   Every finding blocks.
  licenses         each package's license as the SBOM records it, judged by
                   forge.yaml ci.license.allowed when set (anything else blocks),
                   else go-licenses' categories (forbidden blocks, restricted
                   warns). A lockfile rarely records a license: packages without
                   one are counted, not judged (--remote-licenses asks the npm,
                   PyPI and Go registries).
  actions          every GitHub Actions uses: reference not pinned to a commit SHA
                   warns.

A forge.yaml in the tree supplies ci.vuln_scan.exemptions and ci.license
(allowed, exceptions); without one the defaults apply.

Each vulnerability finding suggests ` + "`forge vuln patch <dir> <id> --verify`" + ` when the patcher has a
deterministic route for it in this tree, and the manual bump otherwise.

--json prints the forge.dev/security-report/v1 document. --skip leaves a scanner
out (repeatable: vulnerabilities, secrets, licenses, actions).

--upload records the tree's SBOM on the control plane as the project's source
scan (RecordSourceSBOM), with no release and no environment: run it in the
repository's CI on its default branch and the project's vulnerabilities show on
Reliant Cloud's vulnerability portfolio, rescanned daily against new advisories.
The project is --project, else forge.yaml's name, else the project the env
documents under deploy/envs name. The ref is --ref, else the branch the job or
checkout is on; it is the default branch when it is the one the GitHub Actions
event names (else origin/HEAD), or with --default-branch. Only a default-branch
scan becomes the project's current one. A tree with uncommitted changes is not
uploaded. The control plane is the one the scanned tree's forge project (the
forge.yaml at or above it) declares, else Reliant Cloud; a tree in no forge
project goes to Reliant Cloud. The project forge runs from never decides it.
The credential is forge release record's: --token,
FORGE_CONTROL_PLANE_TOKEN, ` + "`forge login`" + `, or in a GitHub Actions job granted
"permissions: id-token: write" the job's own identity (sbom:write, minted on a
protected ref). A project with no hosted project is recorded by name: signed
in as a person, name the organization to record it in with --org (a token
records in its own org). The outcome is the document's "upload" and one line
on stderr.

Exit codes: 0 nothing blocks and every scanner ran; 1 a finding blocks; 2 a
scanner could not run (missing tool, offline database): an unscanned tree is
never a pass. With --upload, a scan that would exit 0 exits 4 when the upload
was refused (no sign-in or scope, or a control plane that does not take source
SBOMs yet) and 2 when it failed; a scan that exits 1 or 2 keeps its code.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := "."
			if len(args) == 1 {
				dir = args[0]
			}
			return runSecurityScan(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), deps, dir, opts)
		},
	}
	cmd.Flags().BoolVar(&opts.asJSON, "json", false, "print the forge.dev/security-report/v1 document")
	cmd.Flags().BoolVar(&opts.history, "history", false, "scan every commit of the checkout for secrets, not only the files on disk")
	cmd.Flags().BoolVar(&opts.remoteLicenses, "remote-licenses", false, "ask the npm, PyPI and Go module registries for licenses the lockfiles do not record (network)")
	cmd.Flags().StringSliceVar(&opts.skip, "skip", nil, "leave a scanner out: vulnerabilities, secrets, licenses, actions (repeatable, or comma-separated)")
	cmd.Flags().BoolVar(&opts.upload.enabled, "upload", false, "record the tree's SBOM on the control plane as the project's source scan (shown on the vulnerability portfolio, rescanned daily)")
	cmd.Flags().StringVar(&opts.upload.project, "project", "", "with --upload: the project to record it under (default: forge.yaml's name, else the env documents' project)")
	cmd.Flags().StringVar(&opts.upload.ref, "ref", "", "with --upload: the branch scanned (default: the CI job's or the checkout's branch)")
	cmd.Flags().BoolVar(&opts.upload.defaultBranch, "default-branch", false, "with --upload: record the ref as the repository's default branch (default: detected from the GitHub Actions event, else origin/HEAD)")
	cmd.Flags().StringVar(&opts.upload.token, "token", "", "with --upload: a control-plane token with sbom:write or deploy:write (default: FORGE_CONTROL_PLANE_TOKEN, the GitHub Actions job's identity, or this machine's sign-in)")
	cmd.Flags().StringVar(&opts.upload.org, "org", "", "with --upload: the organization to record it in when the project is not a hosted project (needed for a person's forge login; a token's org is its own)")
	cmd.PreRunE = func(cmd *cobra.Command, _ []string) error {
		opts.upload.defaultBranchSet = cmd.Flags().Changed("default-branch")
		if !opts.upload.enabled {
			for _, f := range []string{"project", "ref", "default-branch", "token", "org"} {
				if cmd.Flags().Changed(f) {
					return fmt.Errorf("--%s is an --upload option: add --upload", f)
				}
			}
		}
		return nil
	}
	return cmd
}

func runSecurityScan(ctx context.Context, out, errOut io.Writer, deps securityScanDeps, dir string, opts securityScanOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	skip := map[string]bool{}
	for _, s := range opts.skip {
		s = strings.ToLower(strings.TrimSpace(s))
		if !slices.Contains(securityScanners, s) {
			return fmt.Errorf("--skip %q (expected one of %s)", s, strings.Join(securityScanners, ", "))
		}
		skip[s] = true
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		return fmt.Errorf("forge security scan: %s is not a directory", dir)
	}
	now := deps.vuln.now()
	rep := &securityreport.Report{Schema: securityreport.Schema, Dir: dir, GeneratedAt: now.UTC()}

	var cfg *config.ProjectConfig
	var policyErr error
	if _, err := os.Stat(filepath.Join(abs, config.ProjectConfigFile)); !os.IsNotExist(err) {
		cfg, policyErr = config.LoadProjectDir(abs)
		if policyErr != nil {
			rep.Notes = append(rep.Notes, fmt.Sprintf("%s did not load: %v", config.ProjectConfigFile, policyErr))
		}
	}

	skipped := securityreport.ScannerCoverage{Status: securityreport.StatusSkipped, Reason: "--skip"}
	if skip[securityScanVulns] && skip[securityScanLicenses] && skip[securityScanActions] {
		rep.Coverage.SBOM.ScannerCoverage = securityreport.ScannerCoverage{Status: securityreport.StatusSkipped, Reason: "nothing reads it (--skip)"}
		rep.Coverage.Vulnerabilities = skipped
		rep.Coverage.Licenses.ScannerCoverage = skipped
		rep.Coverage.Actions.ScannerCoverage = skipped
	}
	run := &securityScanRun{deps: deps, errOut: errOut, rep: rep, cfg: cfg, policyErr: policyErr, abs: abs, dir: dir, skip: skip, opts: opts, now: now}
	if rep.Coverage.SBOM.Status != securityreport.StatusSkipped || opts.upload.enabled {
		run.sbom(ctx)
	}

	if skip[securityScanSecrets] {
		rep.Coverage.Secrets.ScannerCoverage = skipped
	} else {
		run.secrets(ctx)
	}

	rep.Finalize()
	if opts.upload.enabled {
		run.upload(ctx)
	}
	if opts.asJSON {
		if err := writeVulnJSON(out, rep); err != nil {
			return err
		}
	} else {
		securityreport.WriteText(out, rep)
	}
	switch rep.ExitCode {
	case securityreport.ExitFail:
		return &exitCodeError{code: exitWrong, verdict: true, msg: "security scan: a finding blocks"}
	case securityreport.ExitIncomplete:
		if rep.Verdict == securityreport.VerdictPass {
			return &exitCodeError{code: exitUndetermined, verdict: true, msg: "security scan: upload failed: " + rep.Upload.Error}
		}
		return &exitCodeError{code: exitUndetermined, verdict: true, msg: "security scan: not scanned: " + strings.Join(rep.NotRun(), "; ")}
	case exitRefused:
		return &exitCodeError{code: exitRefused, verdict: true, msg: "security scan: upload refused: " + rep.Upload.Error}
	}
	return nil
}

// securityScanRun is one scan: its inputs, and the report it fills.
type securityScanRun struct {
	deps      securityScanDeps
	errOut    io.Writer
	rep       *securityreport.Report
	cfg       *config.ProjectConfig
	policyErr error  // a present but unreadable/invalid policy cannot use defaults
	abs       string // the tree, absolute
	dir       string // the tree as the caller named it
	skip      map[string]bool
	opts      securityScanOptions
	now       time.Time
	// sbomDoc is syft's CycloneDX document of the tree, and sbomGenerator
	// what made it ("syft@v1.57.2"): what --upload sends.
	sbomDoc       []byte
	sbomGenerator string
}

// sbom describes the tree with syft, then runs each judgement that reads
// the SBOM: vulnerabilities, licenses, actions.
func (r *securityScanRun) sbom(ctx context.Context) {
	deps, rep, cfg, abs, skip, opts, now := r.deps, r.rep, r.cfg, r.abs, r.skip, r.opts, r.now
	notRun := func(reason string) {
		nr := securityreport.ScannerCoverage{Status: securityreport.StatusNotRun, Reason: reason}
		rep.Coverage.SBOM.ScannerCoverage = nr
		for name, c := range map[string]*securityreport.ScannerCoverage{
			securityScanVulns:    &rep.Coverage.Vulnerabilities,
			securityScanLicenses: &rep.Coverage.Licenses.ScannerCoverage,
			securityScanActions:  &rep.Coverage.Actions.ScannerCoverage,
		} {
			if skip[name] {
				*c = securityreport.ScannerCoverage{Status: securityreport.StatusSkipped, Reason: "--skip"}
			} else {
				*c = securityreport.ScannerCoverage{Status: securityreport.StatusNotRun, Reason: "no SBOM: " + reason}
			}
		}
	}
	syft, version, err := deps.vuln.tool(ctx, toolfetch.Syft, true)
	if err != nil {
		notRun(err.Error())
		return
	}
	name := filepath.Base(abs)
	if cfg != nil && cfg.Name != "" {
		name = cfg.Name
	}
	// The Go module cache is on this machine: reading licenses from it costs
	// nothing. The registries are the network, so only on request.
	env := []string{"SYFT_GOLANG_SEARCH_LOCAL_MOD_CACHE_LICENSES=true"}
	if opts.remoteLicenses {
		env = append(env, "SYFT_GOLANG_SEARCH_REMOTE_LICENSES=true", "SYFT_JAVASCRIPT_SEARCH_REMOTE_LICENSES=true", "SYFT_PYTHON_SEARCH_REMOTE_LICENSES=true")
	}
	sbom, err := deps.syft(ctx, syft, []string{
		"scan", "dir:" + abs, "-o", "cyclonedx-json@1.6", "-q", "--source-name", name,
		"--exclude", "./**/node_modules/**", "--exclude", "./.git/**", "--exclude", "./.forge/**",
	}, env)
	if err != nil {
		notRun("syft: " + err.Error())
		return
	}
	components, err := securityreport.ParseCycloneDX(sbom)
	if err != nil {
		notRun(err.Error())
		return
	}
	r.sbomDoc, r.sbomGenerator = sbom, "syft@"+version
	if rep.Coverage.SBOM.Status == securityreport.StatusSkipped {
		// Produced for --upload alone: nothing else reads it.
		return
	}
	rep.Coverage.SBOM = securityreport.SBOMCoverageOf(components, "syft "+version)
	if note := securityreport.UnlockedDenoImports(abs); note != "" {
		rep.Notes = append(rep.Notes, note)
	}

	if skip[securityScanVulns] {
		rep.Coverage.Vulnerabilities = securityreport.ScannerCoverage{Status: securityreport.StatusSkipped, Reason: "--skip"}
	} else if r.policyErr != nil {
		rep.Coverage.Vulnerabilities = securityreport.ScannerCoverage{Status: securityreport.StatusNotRun, Reason: r.policyErr.Error()}
	} else {
		r.vulns(ctx, sbom)
	}

	if skip[securityScanLicenses] {
		rep.Coverage.Licenses.ScannerCoverage = securityreport.ScannerCoverage{Status: securityreport.StatusSkipped, Reason: "--skip"}
	} else if r.policyErr != nil {
		rep.Coverage.Licenses.ScannerCoverage = securityreport.ScannerCoverage{Status: securityreport.StatusNotRun, Reason: r.policyErr.Error()}
	} else {
		findings, cov, notes := securityreport.LicenseFindings(components, securityLicensePolicy(cfg), now)
		rep.Coverage.Licenses = cov
		rep.Findings = append(rep.Findings, findings...)
		rep.Notes = append(rep.Notes, notes...)
	}

	if skip[securityScanActions] {
		rep.Coverage.Actions.ScannerCoverage = securityreport.ScannerCoverage{Status: securityreport.StatusSkipped, Reason: "--skip"}
	} else {
		findings, cov := securityreport.ActionFindings(components)
		rep.Coverage.Actions = cov
		rep.Findings = append(rep.Findings, findings...)
	}
}

// vulns scans the SBOM with grype and judges it by the default vuln_gate
// with the project's exemptions, as `forge ci vuln-sbom` does, enforced: this
// command reports the verdict, it gates nothing itself.
func (r *securityScanRun) vulns(ctx context.Context, sbom []byte) {
	deps, rep, cfg, abs, dir, errOut := r.deps, r.rep, r.cfg, r.abs, r.dir, r.errOut
	notRun := func(reason string) {
		rep.Coverage.Vulnerabilities = securityreport.ScannerCoverage{Status: securityreport.StatusNotRun, Reason: reason}
	}
	db, err := deps.vuln.openDB(errOut, true)
	if err != nil {
		notRun(err.Error())
		return
	}
	if _, err := db.Ensure(ctx, vulnscan.EnsureOptions{Fetch: true}); err != nil {
		notRun(err.Error())
		return
	}
	scan, err := (&vulnscan.Scanner{DB: db}).ScanSBOM(ctx, sbom)
	if err != nil {
		notRun(err.Error())
		return
	}
	gate := release.DefaultDeliveryPolicy().VulnGate
	gate.Mode = release.DeliveryEnforce
	var exemptions []config.CIVulnExemption
	if cfg != nil {
		exemptions = cfg.CI.VulnScan.Exemptions
	}
	accepted, malformed := sbomScanExemptions(exemptions)
	gate.Exemptions = accepted
	doc := vulnscan.BuildDocument(vulnscan.DocumentInput{
		Gate: gate, Artifacts: []vulnscan.ArtifactScan{{Artifact: dir, Latest: scan}}, Now: deps.vuln.now(),
	})
	for _, m := range malformed {
		doc.Notes = append(doc.Notes, "exemption not honored: "+m)
		rep.Notes = append(rep.Notes, "ci.vuln_scan.exemptions entry not honored: "+m)
	}
	rep.Vulnerabilities = &doc
	if !doc.Gate.Determined {
		notRun(strings.Join(doc.Notes, "; "))
		return
	}
	rep.Coverage.Vulnerabilities = securityreport.ScannerCoverage{Status: securityreport.StatusRan}
	var route securityreport.PatchRoute
	if deps.patchRoute != nil {
		route = deps.patchRoute(ctx, abs, scan.Findings)
	}
	rep.Findings = append(rep.Findings, securityreport.VulnFindings(doc, patchDirArg(dir), route)...)
}

// patchDirArg is dir as `forge vuln patch` reads a directory: it takes an
// argument for an env unless it is "." or holds a path separator.
func patchDirArg(dir string) string {
	if isPatchDir(dir) {
		return dir
	}
	return "./" + dir
}

// planPatchRoute is a read-only vulnpatch plan of the findings: a finding
// it routes is one `forge vuln patch` would bump.
func planPatchRoute(ctx context.Context, dir string, findings []vulnscan.Finding) securityreport.PatchRoute {
	plan, err := vulnpatch.NewPlanContext(ctx, dir, findings, vulnpatch.Options{})
	if err != nil {
		reason := "could not plan: " + err.Error()
		return func(string, vulnscan.Package) (bool, string) { return false, reason }
	}
	type key struct{ id, name, version string }
	routes := map[key]vulnpatch.Result{}
	for _, r := range plan.Results {
		routes[key{r.ID, r.Package.Name, r.Package.Version}] = r
	}
	return func(id string, pkg vulnscan.Package) (bool, string) {
		r, ok := routes[key{id, pkg.Name, pkg.Version}]
		if !ok {
			return false, ""
		}
		if r.Status == vulnpatch.StatusSkipped || r.Ecosystem == "" {
			return false, r.Reason
		}
		return true, ""
	}
}

// securityLicensePolicy is forge.yaml ci.license as the license judgement
// reads it; no config is the default policy.
func securityLicensePolicy(cfg *config.ProjectConfig) securityreport.LicensePolicy {
	var p securityreport.LicensePolicy
	if cfg == nil {
		return p
	}
	p.Allowed = cfg.CI.License.Allowed
	for _, ex := range cfg.CI.License.Exceptions {
		e := securityreport.LicenseException{Package: ex.Module, Reason: ex.Reason}
		if t, ok := ex.ExpiresAt(); ok {
			e.Expires = t
		}
		p.Exceptions = append(p.Exceptions, e)
	}
	return p
}

// secrets runs the pinned gitleaks over the tree's files, or with
// --history over the checkout's commits, into a JSON report.
func (r *securityScanRun) secrets(ctx context.Context) {
	deps, rep, abs, history, errOut := r.deps, r.rep, r.abs, r.opts.history, r.errOut
	cov := &rep.Coverage.Secrets
	cov.Tool = "gitleaks " + cigate.Gitleaks.Version
	cov.Scope = "files"
	if history {
		cov.Scope = "history"
	}
	notRun := func(reason string) {
		cov.ScannerCoverage = securityreport.ScannerCoverage{Status: securityreport.StatusNotRun, Reason: reason}
	}
	if history && !deps.isGitWorkTree(abs) {
		notRun("--history needs a git checkout, and this tree is not one")
		return
	}
	bin, err := deps.gitleaks(ctx, abs, errOut)
	if err != nil {
		notRun(fmt.Sprintf("cannot provide gitleaks %s: %v (install it on PATH, or make `go install` work here)", cigate.Gitleaks.Version, err))
		return
	}
	tmp, err := os.MkdirTemp("", "forge-security-gitleaks-")
	if err != nil {
		notRun(err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	reportPath := filepath.Join(tmp, "report.json")
	argv := []string{bin, "detect", "--source", ".", "--redact", "--no-banner",
		"--exit-code", fmt.Sprint(gitleaksLeakExit), "--report-format", "json", "--report-path", reportPath}
	if !history {
		argv = append(argv, "--no-git")
	}
	var stderr bytes.Buffer
	code, err := deps.runGitleaks(ctx, abs, argv, &stderr)
	switch {
	case err != nil:
		notRun(fmt.Sprintf("gitleaks did not start: %v", err))
		return
	case code != 0 && code != gitleaksLeakExit:
		notRun(fmt.Sprintf("gitleaks exited %d: %s", code, lastLine(stderr.String(), "no output")))
		return
	}
	data, err := os.ReadFile(reportPath) //nolint:gosec // the temp dir this function made
	if err != nil && code == gitleaksLeakExit {
		notRun("gitleaks found secrets but wrote no report: " + err.Error())
		return
	}
	findings, err := securityreport.SecretFindings(data, abs)
	if err != nil {
		notRun(err.Error())
		return
	}
	if code == gitleaksLeakExit && len(findings) == 0 {
		notRun("gitleaks reported a leak its report does not list")
		return
	}
	cov.ScannerCoverage = securityreport.ScannerCoverage{Status: securityreport.StatusRan}
	rep.Findings = append(rep.Findings, findings...)
}
