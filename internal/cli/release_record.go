package cli

// `forge release record` — write down a deploy someone else did.
//
// A team whose own CI builds and deploys adds ONE step after its deploy job:
//
//	forge release record --env prod --version "$TAG" \
//	    --workload api --image "ghcr.io/acme/api@$DIGEST"
//
// and forge's monitoring then has what it keys on: a release in the ledger and
// a promotion of it into the env — the deploy marker `obs changes` lists and
// `obs check` judges. forge builds nothing and applies nothing here. The
// release is RECORD-ONLY (release.Release.RecordOnly): it may name no
// artifacts at all (a version and a commit), and it never binds to an env
// forge itself deploys, so a record can never pose as forge's own deploy. That is
// enforced twice: the control plane refuses the promotion, and before any cut
// this command refuses an env declared in deploy/kcl/<env>/main.k — an env
// forge's KCL declares is one forge applies, and the machine ledger (or a
// control plane that predates record-only) has nothing else to refuse it.
// The one declared env it admits is one whose every workload is bound to
// forge.OnExternal: the team's own tooling deploys it (through the binding's
// hooks, or with none at all), so a record from that tooling's pipeline is
// exactly what the binding is for. It is recorded on the control plane the
// env declares, under the kind its render derives (SELF_MANAGED).
//
// IT NEEDS NO deploy/kcl, AND NO forge.yaml. The project is forge.yaml's
// `name:`, else the `project` of the env's env document (deploy/envs/<env>.yaml,
// what `forge obs init` writes), by obs init's precedence
// (resolveRecordProject). An env document declares an env exactly as
// deploy/kcl does, so the admission above applies to it unchanged: its every
// workload must be bound to the external runtime, and it records on the
// control plane the document declares. The env is ensured on the control
// plane as SELF_MANAGED (forge keeps its ledger, the team's pipeline deploys
// it). Where the record goes:
//
//   - signed in (forge login, FORGE_CONTROL_PLANE_TOKEN, a credential
//     helper), and FORGE_LEDGER is not machine: Reliant cloud;
//   - otherwise: this machine's ledger, with a note saying monitoring cannot
//     see it until it is recorded signed in (`forge ledger import`).
//
// IDEMPOTENT. A CI retry of the same step re-cuts an identical release
// (created=false) and re-promotes the env's current release (a no-op), so it
// records once. The same version with different digests — or, version-only,
// at a different commit — is a conflict, never an overwrite.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/envdoc"
	"github.com/reliant-labs/forge/pkg/release"
)

// defaultForgeConsole is where the forge console lives for Reliant cloud.
// FORGE_CONSOLE_URL points the printed links at another one (a staging
// console in front of a staging control plane).
const defaultForgeConsole = "https://app.reliantlabs.io"

// releaseRecordActorCI is the promotion actor a record made inside CI
// carries: a named automation, as release.Actor documents.
const releaseRecordActorCI = "ci"

type releaseRecordOptions struct {
	env       string
	version   string
	commit    string
	workloads []string
	images    []string
	run       runOptions
	token     string
	jsonOut   bool
	sbom      recordSBOMOptions
	// components is --component-version NAME=VERSION (repeatable).
	components componentVersionsFlag
}

// releaseRecordResult is what `--json` prints, and what the text output says.
type releaseRecordResult struct {
	Project string `json:"project"`
	Env     string `json:"env"`
	Version string `json:"version"`
	Commit  string `json:"commit,omitempty"`
	// Workloads maps each recorded workload to the image it runs
	// (repo@sha256:…). Empty for a version-only record.
	Workloads map[string]string `json:"workloads,omitempty"`
	// Ledger is "hosted" (a control plane) or "machine" (this machine's
	// ledger); Location is the endpoint or directory.
	Ledger   string `json:"ledger"`
	Location string `json:"location"`
	// ReleaseCreated is false when the release was already recorded with the
	// same content (a retry).
	ReleaseCreated bool `json:"release_created"`
	// Promoted is false when the env already ran this release, so nothing
	// was appended.
	Promoted    bool   `json:"promoted"`
	PromotionID string `json:"promotion_id,omitempty"`
	RunURL      string `json:"run_url,omitempty"`
	// ConsoleURL is the release's page in the forge console; empty when the
	// record is not on Reliant cloud.
	ConsoleURL string `json:"console_url,omitempty"`
	// SBOMs is each recorded artifact's SBOM: its digest, or why it has
	// none. Empty when the record names no artifact.
	SBOMs []recordSBOMEntry `json:"sboms,omitempty"`
	// ComponentVersions are the versions of the separately versioned
	// products the recorded release ships (--component-version), as the
	// release records them.
	ComponentVersions map[string]string `json:"component_versions,omitempty"`
}

func newReleaseRecordCmd() *cobra.Command {
	var o releaseRecordOptions
	cmd := &cobra.Command{
		Use:   "record",
		Short: "Record a deploy your own CI did, so monitoring gets a deploy marker",
		Long: `Record that your own pipeline deployed a version to an environment.

forge builds and applies nothing. It writes a RECORD-ONLY release (the version,
the commit, and the image digest of each workload you name) and promotes it
into the env, which is the deploy marker ` + "`forge obs changes`" + ` lists,
` + "`forge obs check`" + ` judges, and the console's Releases page shows as
"recorded by CI".

No deploy/kcl is needed, and no forge.yaml: the project is forge.yaml's ` + "`name:`" + `,
else the one the env's document names (deploy/envs/<env>.yaml, which
` + "`forge obs init`" + ` writes). The env is created on the control plane as
self-managed on first use. A version alone is
enough (--version, with the commit detected from CI); pass --workload/--image
pairs to record the digests your pipeline shipped.

Where it records: an env declared by deploy/kcl or an env document records
only when every workload in it is bound to the external runtime, on the
control plane it declares.
Otherwise, signed in (forge login, or a CI token with deploy:write in
FORGE_CONTROL_PLANE_TOKEN, minted in the web app's Settings → API tokens) it records on Reliant cloud;
not signed in, on this machine's ledger, which monitoring cannot see.

Idempotent: a CI retry records once. The same version with different digests
(or, version-only, a different commit) is refused as a conflict.

SBOMs: each --image gets an SBOM generated from its registry by digest, with
the registry credentials the CI already has (docker login), stored in this
machine's ledger and recorded on the workload. --sbom <workload>=<path> records
one your pipeline produced instead (CycloneDX or SPDX JSON); --sbom-source <dir>
describes a version-only record's source tree; --no-sbom records none. An SBOM
that cannot be produced warns, and the record still succeeds. An env declaring
provenance_sbom off generates none from --image, but still records what --sbom
and --sbom-source supply.

Examples:
  ` + Name() + ` release record --env prod --version v1.4.0
  ` + Name() + ` release record --env prod --version v1.4.0 --commit "$GITHUB_SHA" \
      --workload api --image ghcr.io/acme/api@sha256:<digest> \
      --workload web --image ghcr.io/acme/web@sha256:<digest>
  ` + Name() + ` release record --env staging --version "$CI_COMMIT_TAG" --url "$CI_PIPELINE_URL" --json`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runReleaseRecord(cmd.Context(), o, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.env, "env", "", "Environment your pipeline deployed to (required)")
	f.StringVar(&o.version, "version", "", "Version label of what it deployed, e.g. v1.4.0 (required)")
	f.StringVar(&o.commit, "commit", "", "Commit it was built from (default: detected from CI — GITHUB_SHA, CI_COMMIT_SHA, BUILDKITE_COMMIT — or git HEAD)")
	f.StringArrayVar(&o.workloads, "workload", nil, "Workload it deployed; pair each with an --image, in order (repeatable)")
	f.StringArrayVar(&o.images, "image", nil, "Image the matching --workload runs, pinned by digest: <ref>@sha256:<hex> (repeatable)")
	f.StringVar(&o.run.URL, "url", "", "Link to the CI run (default: detected from the CI environment)")
	f.StringVar(&o.run.ID, "run-id", "", "CI run id, stable across retries (default: detected, or the --url)")
	f.BoolVar(&o.run.None, "no-run", false, "Record no CI run, even inside CI")
	f.StringVar(&o.token, "token", "", "Credential for the control plane, ahead of the env var and the credentials file")
	f.BoolVar(&o.jsonOut, "json", false, "Emit machine-readable JSON")
	f.StringArrayVar(&o.sbom.specs, "sbom", nil, "An SBOM your pipeline produced for a workload, CycloneDX or SPDX JSON: <workload>=<path> (repeatable; default: generated from the workload's --image)")
	f.BoolVar(&o.sbom.noSBOM, "no-sbom", false, "Record without SBOMs (each workload shows as not scanned)")
	f.StringVar(&o.sbom.source, "sbom-source", "", "Version-only records: describe this source tree's lockfiles as the release's SBOM")
	registerComponentVersionFlag(f, &o.components, "Record the version of a separately versioned product the release ships, as NAME=VERSION (repeatable; e.g. reliant=v1.60.0). Evidence, never identity: a re-record that differs only in it is still a retry, and a version already recorded is never replaced")
	_ = cmd.MarkFlagRequired("env")
	_ = cmd.MarkFlagRequired("version")
	return cmd
}

// recordMachineLedger is this machine's ledger for the record's project, the
// one resolveRecordProject resolved: forge.yaml's `name:`, else the env
// document's `project`. machineLedger keys by forge.yaml's name alone, which
// refused a repo whose only forge file is deploy/envs/<env>.yaml ("no name in
// forge.yaml") exactly when it records with no sign-in. It is the store the
// record's SBOMs already go to, so a record and its SBOMs share one ledger.
func recordMachineLedger(projectDir, project string) (envLedger, error) {
	store, err := openRecordSBOMStore(projectDir, project)
	if err != nil {
		return envLedger{}, err
	}
	return envLedger{
		Bindings: machineBindingStore{store: store},
		Releases: machineReleaseLedger{store: store},
	}, nil
}

// recordLedger is where a record goes, and how to describe it.
type recordLedger struct {
	ledger envLedger
	// endpoint is the control plane's URL for a hosted ledger, "" for the
	// machine ledger.
	endpoint string
	// note, when set, is printed to stderr: why the record went where it did.
	note string
}

// recordLedgerOpener selects the ledger a record goes to. declared is the
// env's render when deploy/kcl declares it (admitDeclaredEnv admitted it), nil
// for an env forge does not declare.
type recordLedgerOpener func(ctx context.Context, projectDir, project, env, token string, declared *KCLEntities) (recordLedger, error)

// openRecordLedger is the opener in use. A seam: tests point it at a fake
// control plane or a temporary machine ledger.
var openRecordLedger recordLedgerOpener = defaultRecordLedger

func defaultRecordLedger(ctx context.Context, projectDir, project, env, token string, declared *KCLEntities) (recordLedger, error) {
	selection, err := ledgerSelectionFromEnv()
	if err != nil {
		return recordLedger{}, err
	}
	if selection == ledgerSelectMachine {
		l, err := recordMachineLedger(projectDir, project)
		return recordLedger{ledger: l}, err
	}
	// A declared env records on the control plane it declares, as the kind
	// its render derives; an undeclared one on Reliant cloud, SELF_MANAGED.
	decl, kind := &cloud.Declaration{Endpoint: cloud.DefaultEndpoint}, deploytarget.HostedEnvSelfManaged
	if d := declarationFromEntities(declared); d != nil {
		decl = d
	}
	if k := hostedEnvKindOf(declared); k != "" {
		kind = k
	}
	ep, err := cloud.ResolveEndpoint(env, decl)
	if err != nil {
		return recordLedger{}, err
	}
	ep.ProjectName = project
	cred, cerr := cloud.ResolveCredential(token, ep)
	if cerr != nil {
		if strings.TrimSpace(token) != "" {
			return recordLedger{}, cerr
		}
		l, err := recordMachineLedger(projectDir, project)
		return recordLedger{ledger: l, note: fmt.Sprintf(
			"note: not signed in to %s (%v), so this is recorded on this machine only and monitoring cannot see it. "+
				"To fix it: %s, or set %s to a token with deploy:write minted in the web app (%s), "+
				"then re-run, or move this machine's records with `%s ledger import --from-file-ledger`.",
			ep.URL, cerr, cloud.SignInHint(), ep.TokenEnv, cloud.TokenSettingsWhere(ep.URL), Name())}, err
	}
	return recordLedger{
		ledger:   recordHostedLedger(cloud.NewClient(ep, cred), ep.URL, projectDir, project, kind),
		endpoint: ep.URL,
	}, nil
}

// recordHostedLedger is the control-plane ledger a record cuts on: the code
// source of the checkout, and the SBOM store the record's SBOMs are put in
// (openRecordSBOMStore, keyed by the record's project, which needs no
// forge.yaml), so the cut uploads each workload's SBOM to the control plane
// the way a forge cut does (hostedStore.recordReleaseSBOMs). The SBOMs are
// stored before the cut (recordReleaseIn), so the upload finds their bytes.
func recordHostedLedger(client cloudCaller, endpoint, projectDir, project string, kind deploytarget.HostedEnvKind) envLedger {
	l := attachCodeSource(hostedLedger(client, endpoint, project, kind), projectDir, os.Getenv)
	return attachSBOMStore(l, func() (sbomLedger, error) { return openRecordSBOMStore(projectDir, project) })
}

// reasonRecordOnlyRelease is the control plane's refusal of a record-only
// release bound to an env forge deploys; the client uses the same reason.
const reasonRecordOnlyRelease = "record_only_release"

// renderRecordEnv renders a declared env for admitDeclaredEnv. A seam: tests
// state the render instead of evaluating KCL.
var renderRecordEnv = RenderKCL

// admitDeclaredEnv decides, before anything is cut, whether a record may go
// into an env the project declares (deploy/kcl/<env>/main.k or an env
// document, read through the same render), and returns that env's render
// (nil for an env with no declaration, which always records).
//
// A declared env is one forge applies, so a record-only release must not
// become its current promotion, on any ledger. The control plane refuses it
// too, but the machine ledger has no such check, and a control plane that
// predates record-only would accept it.
//
// The exception is an env whose every workload is bound to forge.OnExternal
// and which declares nothing forge applies itself: the team's own tooling
// deploys it, so recording what that tooling shipped is what the binding is
// for. A render that fails is refused, never guessed at: it cannot show that
// every workload is external. The control plane's refusal stays the final
// check for an env the platform or the hub applies.
func admitDeclaredEnv(ctx context.Context, projectDir, env string) (*KCLEntities, error) {
	decl := filepath.Join("deploy", "kcl", env, "main.k")
	if _, err := os.Stat(filepath.Join(projectDir, decl)); err != nil && !envHasDeclaration(projectDir, env, "") {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil // no declaration: an env forge does not deploy
		}
		// A declaration forge cannot read may still be one it deploys: refuse
		// rather than treat it as absent.
		return nil, fmt.Errorf("cannot tell whether forge deploys environment %q: %w", env, err)
	}
	entities, err := renderRecordEnv(ctx, projectDir, env)
	if err == nil && externalOnlyEnv(entities) {
		return entities, nil
	}
	// The binding to ask for, in the vocabulary of the file that declares
	// the env: an env document spells OnExternal as the external runtime.
	external := "forge.OnExternal"
	if doc := envDocumentRel(projectDir, env); doc != "" {
		decl, external = doc, "`runtime: {type: external}`"
	}
	detail := fmt.Sprintf("environment %q is declared in %s, so forge deploys it; `%s release record` records "+
		"deploys an outside pipeline makes. Deploy it with `%s env deploy %s`, record into an env forge does not declare, "+
		"or bind every workload of %s to %s so your own tooling deploys it (deploy/external)",
		env, decl, Name(), Name(), env, env, external)
	if err == nil && entities != nil && len(entities.Workloads) == 0 {
		// A monitoring-only declaration (what `forge obs init` writes) says
		// where telemetry goes, not what runs, so nothing in it shows that
		// outside tooling deploys the env.
		detail = fmt.Sprintf("environment %q is declared in %s with no workloads, so nothing shows that your own tooling "+
			"deploys it; `%s release record` records into a declared env whose every workload is bound to %s. "+
			"Name the workloads your pipeline deploys there (deploy/record)", env, decl, Name(), external)
		if external != "forge.OnExternal" {
			detail += ", e.g. `workloads: [{name: api, runtime: {type: external}}]`"
		}
	}
	if err != nil {
		detail += fmt.Sprintf(". It does not render, so forge cannot tell whether it is all OnExternal: %v", err)
	}
	return nil, &promoteRefusedError{Reason: reasonRecordOnlyRelease, Detail: detail}
}

// externalOnlyEnv reports an env whose every workload is bound to
// forge.OnExternal and which declares nothing forge applies itself or the
// platform hosts: its own tooling deploys all of it.
func externalOnlyEnv(e *KCLEntities) bool {
	if e == nil || len(e.Workloads) == 0 || len(e.WorkloadsOn(RuntimeExternal)) != len(e.Workloads) {
		return false
	}
	return !e.HasHosted() && !forgeAppliesItselfLocally(e)
}

func runReleaseRecord(ctx context.Context, o releaseRecordOptions, out, errOut io.Writer) error {
	if o.jsonOut {
		defer reserveStdoutForJSON()()
	}
	res, err := recordRelease(ctx, o, errOut)
	if err != nil {
		return err
	}
	if o.jsonOut {
		return writeJSONDocument(out, res)
	}
	printReleaseRecord(out, res)
	return nil
}

func recordRelease(ctx context.Context, o releaseRecordOptions, errOut io.Writer) (releaseRecordResult, error) {
	start, err := cmdutil.ResolutionRoot()
	if err != nil {
		return releaseRecordResult{}, fmt.Errorf("get working directory: %w", err)
	}
	projectDir, project, err := resolveRecordProject(start, strings.TrimSpace(o.env))
	if err != nil {
		return releaseRecordResult{}, err
	}
	return recordReleaseIn(ctx, o, recordScope{projectDir: projectDir, project: project, getenv: os.Getenv}, errOut)
}

// resolveRecordProject is the project a record is filed under, and the
// directory its declarations live in, by `forge obs init`'s precedence:
// forge.yaml `name:`, else the env's own env document's `project`, else the
// one project every env document names. So a repo whose only forge files are
// deploy/envs/<env>.yaml documents records with no forge.yaml at all.
//
// forge.yaml's `name:` wins, but an env document naming another project is
// refused, as obs init refuses it: the document's render stamps its project on
// the env's telemetry (service.namespace), so a record filed under another
// project would be a marker no dashboard lines up with.
func resolveRecordProject(start, env string) (projectDir, project string, err error) {
	cfgPath, err := findProjectConfigFile()
	switch {
	case err == nil:
		projectDir = filepath.Dir(cfgPath)
		if project, err = recordConfigName(cfgPath); err != nil {
			return "", "", err
		}
	case errors.Is(err, ErrProjectConfigNotFound):
		projectDir = envDocumentRoot(start)
	default:
		return "", "", err
	}
	if env != "" {
		doc, ok, derr := readEnvDocumentDeclaration(projectDir, env)
		if derr != nil {
			return "", "", derr
		}
		switch {
		case !ok || doc.Project == "":
		case project == "":
			project = doc.Project
		case doc.Project != project:
			return "", "", fmt.Errorf("%s names project %q, but forge.yaml's name is %q: a release is filed under one project, so make them agree",
				envDocumentRel(projectDir, env), doc.Project, project)
		}
	}
	if project == "" {
		project = envDocumentsProject(projectDir)
	}
	if project == "" {
		return "", "", fmt.Errorf("forge release record cannot tell which project to file this release under: "+
			"declare the env in %s/%s.yaml (`%s obs init %s` writes one; `%s project schema env` prints its schema), "+
			"or add `name: <project>` to forge.yaml", envdoc.Dir, envOrPlaceholder(env), Name(), envOrPlaceholder(env), Name())
	}
	return projectDir, project, nil
}

// recordConfigName is forge.yaml's `name:`, "" when it has none. A forge.yaml
// with no name fails the full load (name is required of a forge project), but
// a record needs nothing else from it, so such a file defers to the env
// documents rather than refusing. Any other load error is the file's, and is
// returned.
func recordConfigName(cfgPath string) (string, error) {
	cfg, err := loadProjectConfigFrom(cfgPath)
	if err == nil {
		return strings.TrimSpace(cfg.Name), nil
	}
	raw, rerr := os.ReadFile(cfgPath) //nolint:gosec // the project's own forge.yaml
	if rerr != nil {
		return "", err
	}
	var named struct {
		Name string `yaml:"name"`
	}
	if yaml.Unmarshal(raw, &named) == nil && strings.TrimSpace(named.Name) == "" {
		return "", nil
	}
	return "", err
}

func envOrPlaceholder(env string) string {
	if env == "" {
		return "<env>"
	}
	return env
}

// envDocumentRoot is the project directory of a repo with no forge.yaml: the
// nearest directory at or above start holding env documents (deploy/envs/),
// the way forge.yaml is found by walking up. start when there is none.
func envDocumentRoot(start string) string {
	for dir := start; ; {
		if fi, err := os.Stat(filepath.Join(dir, envdoc.Dir)); err == nil && fi.IsDir() {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return start
		}
		dir = parent
	}
}

// recordScope is what a record reads from its surroundings: the project and
// the process environment (CI detection). A struct so a test states it.
type recordScope struct {
	projectDir string
	project    string
	getenv     func(string) string
}

func recordReleaseIn(ctx context.Context, o releaseRecordOptions, sc recordScope, errOut io.Writer) (releaseRecordResult, error) {
	env := strings.TrimSpace(o.env)
	version := strings.TrimSpace(o.version)
	if env == "" || version == "" {
		return releaseRecordResult{}, errors.New("--env and --version are required")
	}
	artifacts, workloads, err := recordArtifacts(o.workloads, o.images)
	if err != nil {
		return releaseRecordResult{}, err
	}
	sbomPlan, err := planRecordSBOMs(o.sbom, artifacts)
	if err != nil {
		return releaseRecordResult{}, err
	}
	commit, err := recordCommit(o.commit, sc.getenv)
	if err != nil {
		return releaseRecordResult{}, err
	}
	if commit == "" {
		commit = recordGitHead(sc.projectDir)
	}
	run, err := recordRun(o.run, sc.getenv)
	if err != nil {
		return releaseRecordResult{}, err
	}
	project := sc.project
	declared, err := admitDeclaredEnv(ctx, sc.projectDir, env)
	if err != nil {
		return releaseRecordResult{}, err
	}

	target, err := openRecordLedger(ctx, sc.projectDir, project, env, o.token, declared)
	if err != nil {
		return releaseRecordResult{}, err
	}
	if target.note != "" {
		fmt.Fprintln(errOut, target.note)
	}
	createdAt := time.Now().UTC()
	in := recordInput{
		project: project, env: env, version: version, commit: commit,
		artifacts: artifacts, workloads: workloads, run: run, createdAt: createdAt,
		components: o.components.versions(),
		ci:         runFromEnvironment(sc.getenv) != (release.Run{}) || sc.getenv("CI") != "",
	}
	// ORDER MATTERS: nothing outside this machine is touched until the
	// record is accepted.
	//
	//  1. Every check that can refuse the record without writing: the
	//     flags (above), the release itself, a conflict with the version
	//     already recorded, and the env's current promotion being readable.
	//  2. The SBOMs: syft reads the images (a registry READ) and the
	//     bytes go to this machine's SBOM cache and content-addressed
	//     ledger store, neither of which a refused record leaves wrong (an
	//     unreferenced blob at worst).
	//  3. The cut and the promotion (recordReleaseInto).
	//  4. Only then the post-generate hooks, which WRITE beside images
	//     someone else published (the OCI referrer), and their referrers
	//     are backfilled into the recorded release.
	if err := precheckRecord(ctx, target, in); err != nil {
		return releaseRecordResult{}, err
	}
	sbomRun := recordSBOMRun{projectDir: sc.projectDir, project: project, env: env,
		version: version, createdAt: createdAt, declared: declared, plan: sbomPlan}
	stored := recordReleaseSBOMs(ctx, sbomRun, artifacts, errOut)
	var sourceNotes []string
	in.sourceSBOM, sourceNotes = recordSourceSBOM(ctx, sbomRun, errOut)
	res, err := recordReleaseInto(ctx, target, in)
	if err != nil {
		return res, err
	}
	attachRecordReferrers(ctx, target, sbomRun, artifacts, stored, errOut)
	res.SBOMs = append(sourceSBOMEntry(in.sourceSBOM, sourceNotes), recordSBOMEntries(artifacts)...)
	return res, nil
}

// precheckRecord refuses, before anything is generated or written, a record
// recordReleaseInto would refuse: an invalid release, a version already
// recorded with other content, and an env whose current promotion cannot be
// read. A read that fails refuses too: the cut would need the same ledger.
// (What only the write can decide, the control plane's own refusal of the
// promotion, stays with the write; the hooks run after it.)
func precheckRecord(ctx context.Context, target recordLedger, in recordInput) error {
	rel := recordedRelease(in)
	if err := rel.Validate(); err != nil {
		return err
	}
	existing, err := target.ledger.Releases.Get(ctx, in.version)
	if err != nil {
		return fmt.Errorf("read release %s before recording it: %w", in.version, err)
	}
	if existing != nil {
		if err := release.CheckRecut(*existing, rel); err != nil {
			return recordConflict(in.version, err)
		}
	}
	if _, _, err := target.ledger.Bindings.Current(ctx, in.env); err != nil {
		return fmt.Errorf("read env %s's current release: %w", in.env, err)
	}
	return nil
}

// recordConflict is the refusal of a version already recorded with other
// content.
func recordConflict(version string, err error) error {
	return fmt.Errorf("version %s is already recorded with different content "+
		"(other digests, or — version-only — another commit); a version names one release, so record this one under a new version: %w",
		version, err)
}

// recordedRelease is the release a record cuts.
func recordedRelease(in recordInput) release.Release {
	createdAt := in.createdAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	return release.Release{
		Version:    in.version,
		Project:    in.project,
		Git:        release.Git{Commit: in.commit},
		CreatedAt:  createdAt,
		Artifacts:  in.artifacts,
		Run:        in.run,
		RecordOnly: true,
		SourceSBOM: in.sourceSBOM,

		ComponentVersions: in.components,
	}
}

// recordInput is one record, resolved: what recordReleaseInto writes.
type recordInput struct {
	project, env, version, commit string
	artifacts                     map[string]release.Artifact
	workloads                     map[string]string
	run                           release.Run
	// sourceSBOM is the release's source SBOM (--sbom-source), or nil.
	sourceSBOM *release.SBOMRef
	// components are the release's component versions
	// (--component-version), or nil.
	components map[string]string
	// createdAt is the release's CreatedAt, the instant its SBOM referrers
	// were stamped with; zero means now.
	createdAt time.Time
	// ci marks a record made inside CI: its promotion's actor is "ci".
	ci bool
}

// recordReleaseInto cuts the record-only release and promotes it into the
// env on target: the write half of `forge release record`, shared with the
// hosted release_record tool, which resolves its target from the signed-in
// person instead of this machine.
func recordReleaseInto(ctx context.Context, target recordLedger, in recordInput) (releaseRecordResult, error) {
	project, env, version, commit, workloads, run := in.project, in.env, in.version, in.commit, in.workloads, in.run
	rel := recordedRelease(in)
	if err := rel.Validate(); err != nil {
		return releaseRecordResult{}, err
	}
	created, err := target.ledger.Releases.Cut(ctx, rel)
	if err != nil {
		if errors.Is(err, release.ErrReleaseConflict) {
			return releaseRecordResult{}, recordConflict(version, err)
		}
		return releaseRecordResult{}, fmt.Errorf("record release %s: %w", version, err)
	}

	stored, err := target.ledger.Releases.Get(ctx, version)
	if err != nil {
		return releaseRecordResult{}, fmt.Errorf("read recorded release %s: %w", version, err)
	}
	if stored == nil {
		return releaseRecordResult{}, fmt.Errorf("read recorded release %s: release not found after cut", version)
	}
	// A retry may preserve earlier versions, and older servers may ignore
	// the field entirely. Only claim what the ledger accepted.
	rel.ComponentVersions = stored.ComponentVersions

	before, bound, err := target.ledger.Bindings.Current(ctx, env)
	if err != nil {
		return releaseRecordResult{}, fmt.Errorf("read env %s's current release: %w", env, err)
	}
	p := release.NewPromotion(env, rel, release.KindPromote)
	p.Run = run
	if in.ci {
		p.PromotedBy.Actor = releaseRecordActorCI
	}
	written, err := target.ledger.Bindings.Append(ctx, p, appendGuard{})
	if err != nil {
		return releaseRecordResult{}, fmt.Errorf("record %s as deployed to %s: %w", version, env, err)
	}

	res := releaseRecordResult{
		Project:        project,
		Env:            env,
		Version:        version,
		Commit:         commit,
		Workloads:      workloads,
		Ledger:         "machine",
		Location:       target.ledger.Bindings.Location(),
		ReleaseCreated: created,
		Promoted:       !bound || before.ID != written.ID,
		PromotionID:    written.ID,
		RunURL:         run.URL,

		ComponentVersions: rel.ComponentVersions,
	}
	if target.ledger.Hosted {
		res.Ledger = "hosted"
		res.ConsoleURL = releaseConsoleURL(target.endpoint, project, version)
	}
	return res, nil
}

func printReleaseRecord(w io.Writer, r releaseRecordResult) {
	what := "recorded"
	if !r.ReleaseCreated && !r.Promoted {
		what = "already recorded"
	}
	fmt.Fprintf(w, "✓ %s %s as deployed to %s (%s ledger: %s)\n", what, r.Version, r.Env, r.Ledger, r.Location)
	if r.Commit != "" {
		fmt.Fprintf(w, "  commit   %s\n", r.Commit)
	}
	if label := release.ComponentVersionsLabel(r.ComponentVersions); label != "" {
		fmt.Fprintf(w, "  ships    %s\n", label)
	}
	names := make([]string, 0, len(r.Workloads))
	for name := range r.Workloads {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		fmt.Fprintf(w, "  %-8s %s\n", name, r.Workloads[name])
	}
	if len(names) == 0 {
		fmt.Fprintln(w, "  version-only: no image digests recorded")
	}
	printRecordSBOMs(w, r.SBOMs)
	if r.RunURL != "" {
		fmt.Fprintf(w, "  run      %s\n", r.RunURL)
	}
	if r.ConsoleURL != "" {
		fmt.Fprintf(w, "  console  %s\n", r.ConsoleURL)
	}
	if r.Ledger == "hosted" {
		fmt.Fprintf(w, "next: %s obs check %s --release %s --wait   # did this deploy make things worse?\n", Name(), r.Env, r.Version)
	}
}

// imageDigestRef is <ref>@sha256:<64 hex>: the only image reference a record
// accepts, because a tag names whatever was pushed last and a marker must name
// the bytes that were deployed.
var imageDigestRef = regexp.MustCompile(`^([^@\s]+)@(sha256:[0-9a-f]{64})$`)

// recordArtifacts pairs --workload with --image, in order, into the release's
// artifact set: one shared OCI image per workload, pinned by digest, with the
// repository kept as the artifact's URI.
func recordArtifacts(workloads, images []string) (map[string]release.Artifact, map[string]string, error) {
	if len(workloads) != len(images) {
		return nil, nil, fmt.Errorf("--workload and --image pair up in order: got %d --workload and %d --image", len(workloads), len(images))
	}
	if len(workloads) == 0 {
		return nil, nil, nil
	}
	artifacts := make(map[string]release.Artifact, len(workloads))
	named := make(map[string]string, len(workloads))
	for i, name := range workloads {
		name = strings.TrimSpace(name)
		if name == "" {
			return nil, nil, errors.New("--workload must not be empty")
		}
		if _, dup := artifacts[name]; dup {
			return nil, nil, fmt.Errorf("--workload %s is named twice", name)
		}
		m := imageDigestRef.FindStringSubmatch(strings.TrimSpace(images[i]))
		if m == nil {
			return nil, nil, fmt.Errorf("--image %q for workload %s must be pinned by digest: <ref>@sha256:<64 hex> "+
				"(a tag names whatever was pushed last, not what you deployed)", images[i], name)
		}
		artifacts[name] = release.Artifact{
			Kind:    release.KindOCI,
			Mode:    release.ModeShared,
			Digests: map[string]string{release.SharedVariant: m[2]},
			URI:     m[1],
		}
		named[name] = m[0]
	}
	return artifacts, named, nil
}

// commitPattern is a full or abbreviated git object name.
var commitPattern = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// recordCommit is --commit, else the commit the CI environment names. ""
// means none was given or detected; the caller then asks git.
func recordCommit(flag string, getenv func(string) string) (string, error) {
	if c := strings.ToLower(strings.TrimSpace(flag)); c != "" {
		if !commitPattern.MatchString(c) {
			return "", fmt.Errorf("--commit %q is not a git commit id (7–64 hex characters)", flag)
		}
		return c, nil
	}
	for _, key := range []string{"GITHUB_SHA", "CI_COMMIT_SHA", "BUILDKITE_COMMIT"} {
		if c := strings.ToLower(strings.TrimSpace(getenv(key))); commitPattern.MatchString(c) {
			return c, nil
		}
	}
	return "", nil
}

// recordGitHead is the checkout's full HEAD, or "" when dir is not a git checkout.
// Best-effort: a record without a commit is still a record.
func recordGitHead(dir string) string {
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = dir
	raw, err := cmd.Output()
	if err != nil {
		return ""
	}
	if c := strings.TrimSpace(string(raw)); commitPattern.MatchString(c) {
		return c
	}
	return ""
}

// recordRun is the CI run a record belongs to: the run the environment names
// (GitHub Actions, GitLab CI, Buildkite), with --url/--run-id over it. A --url
// with no run id anywhere uses the url as the id: it is what a retry of the
// same run sends again, which is all a run id has to be.
func recordRun(o runOptions, getenv func(string) string) (release.Run, error) {
	if !o.None && o.ID == "" && o.URL != "" && runFromEnvironment(getenv) == (release.Run{}) {
		o.ID = o.URL
	}
	return o.resolve(getenv)
}

// releaseConsoleURL is the release's page in the forge console, for a record
// on Reliant cloud (or on another control plane when FORGE_CONSOLE_URL names
// its console). "" when no console is known for the endpoint.
func releaseConsoleURL(endpoint, project, version string) string {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("FORGE_CONSOLE_URL")), "/")
	if base == "" {
		if strings.TrimRight(endpoint, "/") != cloud.DefaultEndpoint {
			return ""
		}
		base = defaultForgeConsole
	}
	return base + "/forge/p/" + url.PathEscape(project) + "/releases/" + url.PathEscape(version)
}
