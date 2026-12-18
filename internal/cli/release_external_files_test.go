package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// filesOnlyRelease is what an env of image-less forge.OnExternal workloads
// cuts: one declared build output per workload (an .ipa, a functions bundle),
// each addressed by its version, and no image.
func filesOnlyRelease(version string) release.Release {
	return release.Release{
		Version: version,
		Artifacts: map[string]release.Artifact{
			"ios/build/Acme.ipa":          {Kind: release.KindFile, Mode: release.ModeShared, Version: "412", Integrity: "sha256:" + strings.Repeat("a", 64)},
			"supabase/dist/functions.tgz": {Kind: release.KindFile, Mode: release.ModeShared, Version: "abc1234", Integrity: "sha256:" + strings.Repeat("b", 64)},
		},
	}
}

// An env of only image-less OnExternal workloads (a TestFlight upload and
// Supabase Edge Functions: a native app on Supabase) promotes a release of
// their files with no image pins: each hook ships its file by version. It
// was refused as "contains no container images to deploy", so
// forge.platforms.testflight and supabase could never deploy on their own.
// An env with an image workload still refuses such a release.
func TestPromote_FilesOnlyReleaseOfAnImagelessExternalEnv(t *testing.T) {
	testkit.Slow(t, "renders KCL and execs git")
	dir := writeAppTree(t, map[string]string{
		"ios/Package.swift":          "// swift-tools-version:5.9\n",
		"supabase/config.toml":       "project_id = \"acme\"\n",
		"supabase/functions/hi/x.ts": "Deno.serve(() => new Response('hi'));\n",
	})
	if err := runNewAny(newAnyInput{projectPath: dir, projectName: "acme", inPlace: true, envs: []string{"prod"}}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	rel := filesOnlyRelease("v1.0.0")
	pins, err := promoteTargetPins(t.Context(), dir, "prod", rel)
	if err != nil || len(pins) != 0 {
		t.Fatalf("pins = %v, %v; want a files-only release promoted with no image pins", pins, err)
	}
	if err := testCutRelease(t, dir, rel); err != nil {
		t.Fatalf("cut: %v", err)
	}
	if err := runPromote(context.Background(), "v1.0.0", "prod", promoteOptions{Ledger: declaredLedger(t, dir, "prod")}); err != nil {
		t.Fatalf("promote: %v", err)
	}
	if b, bound, err := testBindings(t, dir).Current(context.Background(), "prod"); err != nil || !bound || b.Release != "v1.0.0" {
		t.Fatalf("binding = %+v, %v, %v; want prod bound to v1.0.0", b, bound, err)
	}

	// The same release, to an env that also runs an image: refused.
	mixed := polyglotRepo(t)
	if err := runNewAny(newAnyInput{projectPath: mixed, projectName: "acme", inPlace: true, envs: []string{"prod"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := promoteTargetPins(t.Context(), mixed, "prod", rel); err == nil || !strings.Contains(err.Error(), "no container images") {
		t.Fatalf("env with an image workload: %v, want the no-images refusal", err)
	}
	// A release of only packages still pins nothing anywhere.
	pkgs := release.Release{Version: "v2", Artifacts: map[string]release.Artifact{"@acme/ui": {Kind: release.KindNPM, Mode: release.ModeShared, Version: "1.0.0"}}}
	if _, err := promoteTargetPins(t.Context(), dir, "prod", pkgs); err == nil {
		t.Fatal("a packages-only release promoted")
	}
}

// commitEnvDoc is an env of one workload a platform builds from git: no
// image, no build, OnExternal.from_commit (what render.GitService sets).
const commitEnvDoc = `apiVersion: forge.dev/env/v1
project: "acme"
env: "prod"
workloads:
  - name: "web"
    runtime:
      type: external
      from_commit: true
      deploy: ["true"]
`

// A workload a platform builds from git (render.GitService) pins the commit
// the release is cut from, as a git artifact keyed by the workload. Before,
// such an env declared "nothing a release can pin" and could not deploy at
// all. The release that pins only it promotes with no image pins, a tree with
// uncommitted changes or no remote is refused, and a release without the pin
// does not cover the env.
func TestRelease_FromCommitWorkloadPinsTheCommit(t *testing.T) {
	testkit.Slow(t, "renders an env document and execs git")
	dir := writeAppTree(t, map[string]string{
		"forge.yaml":            "name: acme\n",
		".gitignore":            ".forge/\n",
		"deploy/envs/prod.yaml": commitEnvDoc,
	})
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "init")
	t.Chdir(dir)
	entities, err := RenderKCL(t.Context(), dir, "prod")
	if err != nil {
		t.Fatal(err)
	}
	if _, empty := releaseCapturesNothing(dir, entities, buildTargetSet{}, buildOptions{env: "prod", release: "v1"}); empty {
		t.Fatal("an env of a from_commit workload was refused as pinning nothing")
	}

	// No remote: the platform could not have built it.
	if err := addExternalCommitArtifacts(t.Context(), dir, entities, map[string]release.Artifact{}); err == nil || !strings.Contains(err.Error(), "no remote") {
		t.Fatalf("no remote: %v", err)
	}
	gitIn(t, dir, "remote", "add", "origin", "https://github.com/acme/web.git")
	head := gitOut(t, dir, "rev-parse", "HEAD")
	artifacts := map[string]release.Artifact{}
	if missing := releaseCoverageGaps(entities, artifacts, "prod"); len(missing) != 1 || !strings.Contains(missing[0], "web (commit pin") {
		t.Fatalf("coverage gaps without the pin = %v", missing)
	}
	if err := addExternalCommitArtifacts(t.Context(), dir, entities, artifacts); err != nil {
		t.Fatal(err)
	}
	a := artifacts["web"]
	if a.Kind != release.KindGit || a.Mode != release.ModeSource || a.Source == nil || a.Source.Commit != head || a.Source.Repo != "github.com/acme/web" {
		t.Fatalf("web artifact = %+v (source %+v), want a git pin of %s", a, a.Source, head)
	}
	if missing := releaseCoverageGaps(entities, artifacts, "prod"); len(missing) != 0 {
		t.Fatalf("coverage gaps with the pin = %v", missing)
	}
	rel := release.Release{Version: "v1", Artifacts: artifacts}
	if err := rel.Artifacts["web"].Validate("web"); err != nil {
		t.Fatalf("the pin is not a valid artifact: %v", err)
	}
	if pins, err := promoteTargetPins(t.Context(), dir, "prod", rel); err != nil || len(pins) != 0 {
		t.Fatalf("pins = %v, %v; want the commit-only release promoted with no image pins", pins, err)
	}
	if got := externalReleaseCommit(&rel, "web"); got != head {
		t.Errorf("FORGE_RELEASE_COMMIT = %q, want %s", got, head)
	}

	// Uncommitted changes are no commit's.
	if err := os.WriteFile(filepath.Join(dir, "x.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := addExternalCommitArtifacts(t.Context(), dir, entities, map[string]release.Artifact{}); err == nil || !strings.Contains(err.Error(), "uncommitted changes") {
		t.Fatalf("dirty tree: %v", err)
	}
}

// The build half of the same env: `forge env build <env> --release` (which
// implies --push) refused it with "no workload declares an image forge builds
// AND pushes", while `forge env deploy <env>` cut the identical release. The
// push plan now has nothing to push and the cut goes ahead; an env with an
// image workload, or a cluster workload missing its image, still refuses.
func TestPushPlan_ImagelessExternalEnvPushesNothingInsteadOfRefusing(t *testing.T) {
	external := func(name string) WorkloadEntity {
		w := filesOnlyShell(name, "", BuildOutput{Path: "build/" + name + ".out"})
		w.Runtime = RuntimeEntity{Type: RuntimeExternal, External: &deploytarget.ExternalRuntime{Deploy: []string{"./ship.sh"}}}
		return w
	}
	filesOnly := &KCLEntities{Workloads: []WorkloadEntity{external("ios-app"), external("functions")}}
	for _, opts := range []buildOptions{
		{env: "prod", push: true, release: "v1.0.0"},
		{env: "prod", push: true, release: "v1.0.0", plan: true},
	} {
		plan, err := resolvePushPlan(opts, filesOnly)
		if err != nil || plan.push || len(plan.destinations) != 0 {
			t.Fatalf("resolvePushPlan(%+v) = %+v, %v; want nothing to push and no refusal", opts, plan, err)
		}
	}

	clusterNoImage := external("api")
	clusterNoImage.Runtime = RuntimeEntity{Type: RuntimeCluster}
	withFrontend := &KCLEntities{Workloads: []WorkloadEntity{external("ios-app")}, Frontends: []FrontendEntity{{Name: "web"}}}
	for name, e := range map[string]*KCLEntities{
		"cluster workload with no image": {Workloads: []WorkloadEntity{external("ios-app"), clusterNoImage}},
		"a frontend beside it":           withFrontend,
	} {
		if _, err := resolvePushPlan(buildOptions{env: "prod", push: true, release: "v1.0.0"}, e); err == nil {
			t.Errorf("%s: a release with nothing to push must still refuse", name)
		}
	}
}

// imagelessExternalFixture is an env of two image-less forge.OnExternal
// workloads whose shell builds declare their files: an .ipa for TestFlight
// and a functions bundle for Supabase.
const imagelessExternalFixture = `{"output": {"workloads": [
  {"name": "ios-app", "kind": "tool", "runtime": {"type": "external", "external": {"deploy": ["./upload.sh"]}},
   "build": {"type": "shell", "cmd": "make ipa", "outputs": [{"path": "build/Acme.ipa"}]}, "spec": {"kind": "tool"}},
  {"name": "functions", "kind": "service", "runtime": {"type": "external", "external": {"deploy": ["./deploy.sh"]}},
   "build": {"type": "shell", "cmd": "make bundle", "outputs": [{"path": "dist/functions.tgz"}]}, "spec": {"kind": "service"}}
]}}`

// `forge env build prod --release <v> --plan` previews the cut of such an env.
// It refused twice: the push plan had no image to push, and the plan's
// coverage counted images only, so a release of declared files "would
// capture no image digest". The real cut hashes those files, so the plan
// records them.
func TestBuildPlan_ReleaseOfImagelessExternalEnvRecordsItsFiles(t *testing.T) {
	planProject(t, imagelessExternalFixture)
	out, err := runBuildCommand(t, "prod", "--release", "v1.0.0", "--plan", "--no-generate")
	if err != nil {
		t.Fatalf("release plan of an image-less external env: want nil, got %v\n%s", err, out)
	}
	for _, want := range []string{
		"would record: functions/dist/functions.tgz, ios-app/build/Acme.ipa",
		"every artifact the env declares would be in the ledger",
		"Nothing was built or pushed",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("plan output lacks %q:\n%s", want, out)
		}
	}
}

// A from_commit workload's release content is its commit pin, which the cut
// adds (addExternalCommitArtifacts). `forge env build prod --release <v>
// --plan` previews that cut, so it must count the pin too: without it the
// plan's coverage reported "web (commit pin …)" missing and refused a cut the
// real build makes.
func TestBuildPlan_ReleaseOfFromCommitEnvRecordsItsCommitPin(t *testing.T) {
	planProject(t, `{"output": {"workloads": [
  {"name": "web", "kind": "service", "runtime": {"type": "external", "deploy": ["true"], "from_commit": true}, "spec": {"kind": "service"}}
]}}`)
	out, err := runBuildCommand(t, "prod", "--release", "v1.0.0", "--plan", "--no-generate")
	if err != nil {
		t.Fatalf("release plan of a from_commit env: want nil, got %v\n%s", err, out)
	}
	for _, want := range []string{
		"would record: web",
		"every artifact the env declares would be in the ledger",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("plan output lacks %q:\n%s", want, out)
		}
	}
}
