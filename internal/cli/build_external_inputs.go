// build_external_inputs.go decides whether a ShellBuild that declares its
// `inputs` can be skipped: its fingerprint (command, cwd, env, platform,
// destination and the content of every input) equals the one its last
// SUCCESSFUL build recorded, and the registry still serves the digest that
// build pushed at that tag. Anything forge cannot prove runs the command.
package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/buildtarget"
)

// rebuildFlagHelp is --rebuild's help on every command that builds an env.
const rebuildFlagHelp = "Run every ShellBuild's command, even one whose declared inputs are unchanged since its last successful build (or, with --release, since the previous release) and whose image is still in the registry; with --release, also build every DockerBuild that would reuse an earlier release's image"

// shellInputsVerdict is what a ShellBuild's declared inputs say about running
// its command.
type shellInputsVerdict struct {
	// fp is the inputs' fingerprint before the command runs; nil when the
	// build declares no inputs or they could not be fingerprinted. A
	// successful run records it.
	fp *buildtarget.Fingerprint
	// reuse is the state of the last successful build when this one is up
	// to date; nil means run the command.
	reuse *buildtarget.State
	// releaseFP is the inputs fingerprinted the way a release compares them
	// (tag and checkout location masked); set on a --release build so its
	// state, and so the release, records it. See
	// build_external_release_reuse.go.
	releaseFP *buildtarget.Fingerprint
	// carry is the earlier release's image a --release build reuses because
	// the declared inputs are unchanged; nil means run the command.
	carry *releaseCarry
	// reason says why the command runs despite declared inputs.
	reason string
	// hashed is the time spent fingerprinting; took adds the state read and
	// the registry check.
	hashed, took time.Duration
}

// externalBuildInputs is the ShellBuild's declared inputs, nil for a build
// that declares none (or is not a ShellBuild).
func externalBuildInputs(svc WorkloadEntity) []string {
	if sh := svc.shell(); sh != nil && len(sh.Inputs) > 0 {
		return sh.Inputs
	}
	return nil
}

// shellBuildFingerprint fingerprints the inputs together with everything
// else the command's output depends on. It is a SUPERSET of the artifact
// identity (externalArtifactIdentity, embedded whole), plus what only an
// execution knows: the pushed reference, the effective environment
// (spec.BuildEnv, which must already carry the built_images overlay, so a
// parent rebuilt to a new digest changes every child's fingerprint), the
// recipe name and output name, and the CONTENT of a declared inputs_file. A
// field that cannot be hashed — an unreadable inputs_file — is an error,
// which refuses reuse and runs the command.
func shellBuildFingerprint(svc WorkloadEntity, spec buildtarget.Spec, cwd, projectDir string, opts buildOptions) (buildtarget.Fingerprint, error) {
	canonical, err := filepath.Abs(cwd)
	if err != nil {
		return buildtarget.Fingerprint{}, err
	}
	if canonical, err = filepath.EvalSymlinks(canonical); err != nil {
		return buildtarget.Fingerprint{}, err
	}
	env := spec.BuildEnv
	if env == nil {
		env = map[string]string{}
	}
	inputsFileDigest, err := shellBuildInputsFileDigest(svc, projectDir)
	if err != nil {
		return buildtarget.Fingerprint{}, err
	}
	outputName := shellBuildOutputName(svc)
	recipe, err := json.Marshal(struct {
		Identity         externalArtifactIdentity `json:"identity"`
		Ref              string                   `json:"ref"`
		Env              map[string]string        `json:"env"`
		Unit             string                   `json:"unit"`
		OutputName       string                   `json:"output_name"`
		InputsFileDigest string                   `json:"inputs_file_digest"`
		PGOProfiles      map[string]string        `json:"pgo_profiles,omitempty"`
	}{externalBuildIdentity(svc, canonical, opts), externalPushedRef(svc, spec.Tag, opts.pushPlan.pushBase), env,
		svc.Build.Unit, outputName, inputsFileDigest, shellBuildPGODigests(svc, projectDir)})
	if err != nil {
		return buildtarget.Fingerprint{}, err
	}
	return buildtarget.FingerprintInputs(shellBuildInputScope(canonical, projectDir), externalBuildInputs(svc), recipe)
}

// shellBuildInputsFileDigest is the content address of a declared
// inputs_file, "" when none is declared. An unreadable one is an error, which
// refuses reuse and runs the command.
func shellBuildInputsFileDigest(svc WorkloadEntity, projectDir string) (string, error) {
	f := svc.Build.InputsFile
	if f == "" {
		return "", nil
	}
	data, err := os.ReadFile(resolveProjectPath(projectDir, f))
	if err != nil {
		return "", fmt.Errorf("inputs_file: %w", err)
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// shellBuildPGODigests is the content address of each profile the
// ShellBuild's pgo names ("absent" for one not written yet), keyed by its
// path: a refreshed default.pgo changes what the command's `go build`
// compiles, and a typical inputs glob (`**/*.go`) does not select it. nil for
// a build whose pgo names nothing, so its fingerprint is what it always was.
// A binary whose PGO is off still counts: forge does not edit the command, so
// its `go build` reads the file regardless.
func shellBuildPGODigests(svc WorkloadEntity, projectDir string) map[string]string {
	sh := svc.shell()
	if sh == nil || len(sh.PGO) == 0 {
		return nil
	}
	out := map[string]string{}
	for _, k := range sortedKeys(sh.PGO) {
		pkg, s, err := shellPGOBinary(sh, k, "", nil)
		if err != nil {
			continue // refused at render (ResolvePGOBinaries)
		}
		p := PGOBinary{Package: pkg, PGO: s}.ProfilePath()
		digest := "absent"
		if data, err := os.ReadFile(resolveProjectPath(projectDir, filepath.FromSlash(p))); err == nil {
			sum := sha256.Sum256(data)
			digest = "sha256:" + hex.EncodeToString(sum[:])
		}
		out[p] = digest
	}
	return out
}

// shellBuildOutputName is the ShellBuild's declared output_name, "" for any
// other build.
func shellBuildOutputName(svc WorkloadEntity) string {
	if sh := svc.shell(); sh != nil {
		return sh.OutputName
	}
	return ""
}

// shellBuildInputScope is where a ShellBuild's inputs may come from: its cwd,
// and the directory holding the project — the workspace of sibling
// checkouts a ShellBuild's own cwd already reaches (`cwd = "../reliant"`).
// Nothing beyond it is read, and no symlink carries a read out of it.
func shellBuildInputScope(cwd, projectDir string) buildtarget.InputScope {
	scope := buildtarget.InputScope{Cwd: cwd}
	if abs, err := filepath.Abs(projectDir); err == nil {
		scope.Roots = []string{filepath.Dir(abs)}
		// A build context may reach the repository root, so inputs may too.
		// Appended, so the labels of the roots before it do not move.
		if repo := buildtarget.EnclosingRepository(abs); repo != "" && repo != scope.Roots[0] {
			scope.Roots = append(scope.Roots, repo)
		}
	}
	return scope
}

// checkShellBuildInputs fingerprints a ShellBuild's declared inputs and
// decides whether its last successful build — or, for a --release build, an
// earlier release's image (base) — can stand in for running it. base is
// consulted only by a --release build and may be nil otherwise.
func checkShellBuildInputs(ctx context.Context, svc WorkloadEntity, spec buildtarget.Spec, cwd string, opts buildOptions, projectDir string, base *releaseReuseBase) shellInputsVerdict {
	if externalBuildInputs(svc) == nil {
		if releaseBuildCanCarry(opts) && svc.Image != "" {
			return shellInputsVerdict{reason: "it declares no inputs, so nothing proves an earlier release's image is what it would build"}
		}
		return shellInputsVerdict{}
	}
	if opts.composition != nil {
		// A snapshot-composition release records the builder's receipt,
		// which only a run produces. An unchanged workload is carried from
		// the base promotion by leaving it unselected instead.
		return shellInputsVerdict{reason: "a selected build in a snapshot-composition release always runs its command (leave an unchanged workload unselected to carry it from the base)"}
	}
	start := time.Now()
	v := shellInputsVerdict{}
	fp, err := shellBuildFingerprint(svc, spec, cwd, projectDir, opts)
	if err != nil {
		v.reason = fmt.Sprintf("could not fingerprint its inputs (%v)", err)
		v.took = time.Since(start)
		return v
	}
	v.fp = &fp
	v.hashed = time.Since(start)
	if releaseBuildCanCarry(opts) {
		return checkReleaseCarry(ctx, svc, spec, cwd, opts, projectDir, base, v)
	}
	if opts.rebuild {
		v.reason = "forced by --rebuild"
		v.took = time.Since(start)
		return v
	}
	prev, err := buildtarget.ReadState(projectDir, opts.env, svc.Name)
	if err != nil {
		v.reason = fmt.Sprintf("its build state is unreadable (%v)", err)
		v.took = time.Since(start)
		return v
	}
	if prev != nil && !buildtarget.StateBelongsTo(prev, opts.env, svc.Name) {
		prev = nil
	}
	repo := externalPushedRepository(svc, opts.pushPlan.pushBase)
	ok, why := shellBuildReusable(ctx, prev, fp.Digest, svc.Image != "", repo, spec.Tag, externalImageDigestResolver)
	if ok {
		v.reuse = prev
	} else {
		v.reason = why
	}
	v.took = time.Since(start)
	return v
}

// shellBuildReusable reports whether prev — the state the last successful
// build of this workload recorded — can stand in for running the command
// again, and if not, why. The registry is consulted last, and only when
// everything recorded already agrees.
func shellBuildReusable(ctx context.Context, prev *buildtarget.State, fingerprint string, hasImage bool, repo, tag string,
	resolve func(context.Context, string) (string, []string, error)) (bool, string) {
	switch {
	case !hasImage:
		return false, "the workload declares no image, so nothing proves the last build's output still exists"
	case prev == nil:
		return false, "no successful build recorded"
	case prev.InputsFingerprint == "":
		return false, "the last successful build recorded no inputs fingerprint"
	case prev.InputsFingerprint != fingerprint:
		return false, "inputs changed since the last successful build (" + shortFingerprint(prev.InputsFingerprint) + " → " + shortFingerprint(fingerprint) + ")"
	case prev.Image != repo || prev.Tag != tag:
		return false, fmt.Sprintf("the last build pushed %s:%s, this one pushes %s:%s", prev.Image, prev.Tag, repo, tag)
	case prev.Digest == "":
		return false, "the last build's pushed digest was never resolved"
	}
	ref := repo + ":" + tag
	digest, _, err := resolve(ctx, ref)
	if err != nil {
		return false, fmt.Sprintf("could not confirm %s is still in the registry (%v)", ref, err)
	}
	if digest != prev.Digest {
		return false, fmt.Sprintf("the registry serves %s at %s, not the %s the last build pushed", digest, ref, prev.Digest)
	}
	return true, ""
}

// shortFingerprint abbreviates a "sha256:<hex>" fingerprint for a log line.
func shortFingerprint(fp string) string {
	hex := strings.TrimPrefix(fp, "sha256:")
	if len(hex) > 12 {
		hex = hex[:12]
	}
	return hex
}

// describeFingerprint is the "<n> files, <size> in <took>" a log line shows,
// so the cost of the check is visible beside what it saved.
func describeFingerprint(fp *buildtarget.Fingerprint, took time.Duration) string {
	if fp == nil {
		return ""
	}
	return fmt.Sprintf("%s, %d files, %.1f MB hashed in %s", shortFingerprint(fp.Digest), fp.Files, float64(fp.Bytes)/(1<<20), took.Truncate(time.Millisecond))
}

// warnSelfModifiedInputs re-fingerprints after a successful run and warns when
// the command changed its own declared inputs. Such a build can never be
// skipped: the next run sees inputs that differ from the ones it recorded.
func warnSelfModifiedInputs(svc WorkloadEntity, spec buildtarget.Spec, cwd, projectDir string, opts buildOptions, before *buildtarget.Fingerprint) {
	if before == nil {
		return
	}
	after, err := shellBuildFingerprint(svc, spec, cwd, projectDir, opts)
	if err != nil || after.Digest == before.Digest {
		return
	}
	changed := after.Changed(*before)
	more := ""
	if len(changed) > 5 {
		more = fmt.Sprintf(" and %d more", len(changed)-5)
		changed = changed[:5]
	}
	fmt.Printf("[build] %s: warning: the command changed its own declared inputs (%s%s), so it will run again next time; "+
		"exclude its outputs from inputs with `!<pattern>`\n", svc.Name, strings.Join(changed, ", "), more)
}
