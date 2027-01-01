package cli

// `forge security scan --upload`: the tree's SBOM recorded on the control
// plane as its project's source scan (VulnerabilityService.RecordSourceSBOM),
// for a repository forge does not deploy. The control plane scans it with its
// own grype, shows its findings as the project's source row on the
// vulnerability portfolio, and rescans the project's current one (its newest
// default-branch scan) daily against new advisories: what a release's SBOM
// gets, with no release and no environment.
//
// NEVER CHANGES THE VERDICT. The scan's own verdict and findings are this
// machine's; the upload's outcome is the document's `upload` and one line on
// stderr. Only a scan that passes exits on the upload: 4 when it was refused,
// 2 when it failed.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/securityreport"
	"github.com/reliant-labs/forge/pkg/accesstoken"
)

// procRecordSourceSBOM is the control plane's source-scan upload.
const procRecordSourceSBOM = "controlplane.v1.VulnerabilityService/RecordSourceSBOM"

// securitySBOMFormat is the format the scan asks syft for, as the control
// plane names it.
const securitySBOMFormat = "cyclonedx-json@1.6"

// securityUploadOptions are --upload and the flags that name what it records.
type securityUploadOptions struct {
	enabled bool
	project string
	ref     string
	// defaultBranch is --default-branch; defaultBranchSet says it was given
	// (else the default branch is detected).
	defaultBranch    bool
	defaultBranchSet bool
	token            string
	// org is --org: the organization a project with no hosted project is
	// recorded in, which a person's login must name (the control plane never
	// picks a default org for it).
	org string
}

// securityUploadControlPlane is the control plane a source scan of a tree in
// the project at projectDir is recorded on: the one that project's envs
// declare, else Reliant cloud, as for test runs. projectDir "" is a tree in
// no forge project (any stack): Reliant cloud, never the project forge runs
// from. A seam: tests point it at a fake.
var securityUploadControlPlane = func(ctx context.Context, projectDir string) (*cloud.Declaration, error) {
	if projectDir == "" {
		return &cloud.Declaration{Endpoint: cloud.DefaultEndpoint}, nil
	}
	return projectControlPlane(ctx, projectDir, "source scans")
}

// securityUploadEnv reads the environment (GitHub Actions' variables). A seam.
var securityUploadEnv = os.Getenv

// securitySource is what a source scan records about the tree.
type securitySource struct {
	ref           string
	defaultBranch bool
	commit        string
	runURL        string
	// note says what could not be told, for stderr.
	note string
}

// upload records r.sbomDoc as the project's source scan and sets
// r.rep.Upload (and the exit code a passing scan takes from it).
func (r *securityScanRun) upload(ctx context.Context) {
	up := r.sendSourceSBOM(ctx)
	r.rep.Upload = up
	if up.Status != securityreport.UploadOK && r.rep.Verdict == securityreport.VerdictPass {
		r.rep.ExitCode = securityreport.ExitIncomplete
		if up.Status == securityreport.UploadRefused {
			r.rep.ExitCode = exitRefused
		}
	}
	fmt.Fprintln(r.errOut, securityUploadNote(up))
}

// securityUploadNote is the one stderr line an upload prints.
func securityUploadNote(up *securityreport.Upload) string {
	if up.Status != securityreport.UploadOK {
		return fmt.Sprintf("forge security scan: upload %s: %s", up.Status, up.Error)
	}
	what := "recorded"
	if !up.Created {
		what = "already recorded"
	}
	line := fmt.Sprintf("forge security scan: SBOM %s as %s's source scan of %s on %s (%s, scan %s)",
		what, up.Project, up.Ref, up.Endpoint, up.Digest, strings.ToLower(strings.TrimPrefix(up.ScanState, "VULNERABILITY_SCAN_STATE_")))
	if !up.DefaultBranch {
		line += "; not the default branch, so it is not the project's current source scan (--default-branch says it is)"
	}
	return line
}

// sendSourceSBOM is the upload; every outcome is in the returned Upload.
func (r *securityScanRun) sendSourceSBOM(ctx context.Context) *securityreport.Upload {
	opts := r.opts.upload
	up := &securityreport.Upload{}
	fail := func(status, format string, args ...any) *securityreport.Upload {
		up.Status, up.Error = status, fmt.Sprintf(format, args...)
		return up
	}
	if len(r.sbomDoc) == 0 {
		return fail(securityreport.UploadFailed, "no SBOM of the tree to send: %s", orDash(r.rep.Coverage.SBOM.Reason))
	}
	up.Project = strings.TrimSpace(opts.project)
	if up.Project == "" {
		up.Project = ledgerProjectName(r.abs)
	}
	if up.Project == "" {
		return fail(securityreport.UploadFailed, "no project to record it under: name one with --project <name> (or set forge.yaml's name)")
	}
	src, err := r.sourceOf(ctx)
	if err != nil {
		return fail(securityreport.UploadFailed, "%v", err)
	}
	up.Ref, up.DefaultBranch, up.Commit = src.ref, src.defaultBranch, src.commit
	if src.note != "" {
		fmt.Fprintln(r.errOut, "forge security scan: note: "+src.note)
	}

	// The destination, its credential's env var and the project binding are
	// the SCANNED tree's project's (the forge.yaml at or above it), never
	// the one forge runs from: its SBOM goes where its own project says.
	projectDir := cmdutil.FindProjectRootFrom(r.abs)
	decl, err := securityUploadControlPlane(ctx, projectDir)
	if err != nil {
		return fail(securityreport.UploadFailed, "%v", err)
	}
	ep, err := cloud.ResolveEndpoint("", decl)
	if err != nil {
		return fail(securityreport.UploadFailed, "%v", err)
	}
	ep.ProjectName = up.Project
	if pid := boundProjectIDIn(projectDir, ep); pid != "" {
		ep.ProjectID = pid
	}
	up.Endpoint = ep.URL
	// sbom:write is federatable: in a GitHub Actions job granted `id-token:
	// write`, the job's own OIDC identity is exchanged for it (the control
	// plane mints it on a protected ref only).
	cred, err := cloud.ResolveCredentialFor(opts.token, ep, accesstoken.ScopeSBOMWrite)
	if why, refused := cloud.CIIdentityRefusal(err); refused {
		return fail(securityreport.UploadRefused, "%s refused this job's GitHub Actions OIDC token: %s (or set %s to a token with %s)",
			ep.URL, why, ep.TokenEnv, accesstoken.ScopeSBOMWrite)
	}
	if err != nil {
		return fail(securityreport.UploadRefused, "not signed in to %s (%v); to fix it: %s, set %s to a token with %s (%s), "+
			"or in GitHub Actions grant the job `permissions: id-token: write`",
			ep.URL, firstLine(err.Error()), cloud.SignInHint(), ep.TokenEnv, accesstoken.ScopeSBOMWrite, cloud.TokenSettingsWhere(ep.URL))
	}
	org := strings.TrimSpace(opts.org)
	if cred.Kind == "human" && ep.ProjectID == "" {
		// A person's login has no org of its own, and the cloud client
		// would resolve the project as a hosted project, failing for a
		// source-only one. With --org the project is a label recorded in
		// that org (the control plane still targets a hosted project of that
		// name in its own org): no lookup. Without it, a hosted project is
		// looked up and recorded by id as always; none is refused here,
		// naming --org, since the control plane never picks a default org.
		if org != "" {
			ep.ProjectName = ""
		} else {
			id, err := lookupHostedProjectID(ctx, cloud.NewClient(ep, cred), up.Project)
			switch {
			case err != nil:
				return fail(securityreport.UploadFailed, "could not look up project %s on %s: %s", up.Project, ep.URL, firstLine(err.Error()))
			case id == "":
				return fail(securityreport.UploadFailed, "project %s is not a hosted project in any of your organizations on %s, so a person's login must name the organization to record its source scan in: "+
					"add --org <organization id> (or upload with a token, which records in its own organization)", up.Project, ep.URL)
			}
			ep.ProjectID = id
		}
	}
	client := cloud.NewClient(ep, cred)
	// A session's credential (a Reliant daemon's, or `forge login`) is
	// elevated for sbom:write before the upload, as a test-run upload is for
	// tests:write; an explicit or CI-identity token is presented as it is.
	client.DeclareScope(string(accesstoken.ScopeSBOMWrite), procRecordSourceSBOM)

	gz, err := gzipBytes(r.sbomDoc)
	if err != nil {
		return fail(securityreport.UploadFailed, "compress the SBOM: %v", err)
	}
	req := map[string]any{
		"project":       up.Project,
		"ref":           src.ref,
		"defaultBranch": src.defaultBranch,
		"sbom":          gz, // []byte: proto3 JSON's base64
		"encoding":      sbomEncodingGzip,
		"format":        securitySBOMFormat,
		"generator":     r.sbomGenerator,
	}
	if src.commit != "" {
		req["commitSha"] = src.commit
	}
	if src.runURL != "" {
		req["runUrl"] = src.runURL
	}
	if org != "" {
		req["orgId"] = org
	}
	var resp struct {
		Digest         string `json:"digest"`
		Created        bool   `json:"created"`
		ScanState      string `json:"scanState"`
		ComponentCount int32  `json:"componentCount"`
	}
	if err := client.Call(cloud.WithRequestTimeout(ctx, sbomUploadTimeout(len(gz))), procRecordSourceSBOM, req, &resp); err != nil {
		switch {
		case hostedUnimplemented(err):
			return fail(securityreport.UploadRefused, "the control plane at %s does not take source SBOMs yet (RecordSourceSBOM is not served); the scan's findings above are this machine's only", ep.URL)
		case hostedErrorHasCode(err, cloud.CodePermissionDenied), hostedErrorHasCode(err, cloud.CodeUnauthenticated):
			return fail(securityreport.UploadRefused, "the control plane at %s refused it: %s (a token needs %s or deploy:write)", ep.URL, firstLine(err.Error()), accesstoken.ScopeSBOMWrite)
		}
		return fail(securityreport.UploadFailed, "could not record it on %s: %s", ep.URL, firstLine(err.Error()))
	}
	sum := sha256.Sum256(r.sbomDoc)
	if want := "sha256:" + hex.EncodeToString(sum[:]); resp.Digest != want {
		return fail(securityreport.UploadFailed, "the control plane at %s recorded digest %q for an SBOM whose digest is %s", ep.URL, resp.Digest, want)
	}
	up.Status, up.Digest, up.Created, up.ScanState = securityreport.UploadOK, resp.Digest, resp.Created, resp.ScanState
	return up
}

// procResolveHostedProject resolves a project name to the hosted project a
// person's login can see.
const procResolveHostedProject = "controlplane.v1.DeployService/ResolveHostedProject"

// lookupHostedProjectID is the id of the hosted project named project, as the
// cloud client resolves one for a person's login; "" when there is none
// (NotFound: a source-only project).
func lookupHostedProjectID(ctx context.Context, c *cloud.Client, project string) (string, error) {
	var reply struct {
		ProjectID string `json:"projectId"`
		OrgID     string `json:"orgId"`
	}
	if err := c.Call(ctx, procResolveHostedProject, map[string]any{"name": project}, &reply); err != nil {
		if hostedErrorHasCode(err, cloud.CodeNotFound) {
			return "", nil
		}
		return "", err
	}
	if reply.ProjectID == "" || reply.OrgID == "" {
		return "", fmt.Errorf("the control plane returned an incomplete project identity")
	}
	return reply.ProjectID, nil
}

// sourceOf is the ref, commit and CI run the scan describes. The ref is
// --ref, else the GitHub Actions job's branch (a pull request's head branch,
// else the pushed ref), else the checkout's. The commit is the checkout's
// HEAD; a tree with uncommitted changes to tracked files is refused, because
// no commit describes it. Not a git checkout: no commit, and --ref is needed.
func (r *securityScanRun) sourceOf(ctx context.Context) (securitySource, error) {
	opts, git, env := r.opts.upload, r.deps.git, securityUploadEnv
	var src securitySource
	inGit := r.deps.isGitWorkTree != nil && r.deps.isGitWorkTree(r.abs) && git != nil
	if inGit {
		dirty, err := git(ctx, r.abs, "status", "--porcelain", "--untracked-files=no")
		if err != nil {
			return src, fmt.Errorf("read whether the tree has uncommitted changes: %v", err)
		}
		if dirty != "" {
			return src, fmt.Errorf("the tree has uncommitted changes, and no commit describes it: commit, then scan again")
		}
		head, err := git(ctx, r.abs, "rev-parse", "--verify", "HEAD")
		if err != nil || !testUploadShaForm.MatchString(strings.ToLower(head)) {
			return src, fmt.Errorf("read the checkout's commit: %v", orErr(err, "not a full commit id: "+head))
		}
		src.commit = strings.ToLower(head)
	}

	inActions := env("GITHUB_ACTIONS") == "true"
	src.ref = strings.TrimSpace(opts.ref)
	if src.ref == "" && inActions {
		src.ref = strings.TrimSpace(env("GITHUB_HEAD_REF"))
		if src.ref == "" && env("GITHUB_REF_TYPE") == "branch" {
			src.ref = strings.TrimSpace(env("GITHUB_REF_NAME"))
		}
	}
	if src.ref == "" && inGit {
		if b, err := git(ctx, r.abs, "rev-parse", "--abbrev-ref", "HEAD"); err == nil && b != "HEAD" {
			src.ref = b
		}
	}
	if src.ref == "" {
		return src, fmt.Errorf("could not tell which branch was scanned (a detached checkout, or not a git checkout): name it with --ref <branch>")
	}

	if opts.defaultBranchSet {
		src.defaultBranch = opts.defaultBranch
	} else {
		def := ""
		if inActions {
			def = githubEventDefaultBranch(env("GITHUB_EVENT_PATH"))
		}
		if def == "" && inGit {
			if h, err := git(ctx, r.abs, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
				def = strings.TrimPrefix(h, "origin/")
			}
		}
		switch {
		case def == "":
			src.note = fmt.Sprintf("could not tell the repository's default branch, so %s is recorded as another branch: pass --default-branch if it is the default", src.ref)
		default:
			src.defaultBranch = def == src.ref
		}
	}
	if inActions {
		server, repo, run := env("GITHUB_SERVER_URL"), env("GITHUB_REPOSITORY"), env("GITHUB_RUN_ID")
		if server != "" && repo != "" && run != "" {
			src.runURL = strings.TrimSuffix(server, "/") + "/" + repo + "/actions/runs/" + run
		}
		if src.commit == "" && testUploadShaForm.MatchString(env("GITHUB_SHA")) {
			src.commit = env("GITHUB_SHA")
		}
	}
	return src, nil
}

// githubEventDefaultBranch is repository.default_branch of the GitHub
// Actions event at path, "" when it cannot be read.
func githubEventDefaultBranch(path string) string {
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(path) //nolint:gosec // the runner's own event file
	if err != nil {
		return ""
	}
	var event struct {
		Repository struct {
			DefaultBranch string `json:"default_branch"`
		} `json:"repository"`
	}
	if json.Unmarshal(data, &event) != nil {
		return ""
	}
	return strings.TrimSpace(event.Repository.DefaultBranch)
}

func orErr(err error, fallback string) string {
	if err != nil {
		return err.Error()
	}
	return fallback
}
