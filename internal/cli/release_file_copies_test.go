package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/internal/sbomoci/ocitest"
	"github.com/reliant-labs/forge/pkg/release"
)

// fileCopyEntities is an env with one OnExternal workload, edge, whose build
// declares one output: a Supabase-style functions bundle.
func fileCopyEntities(irreversible string, keep *bool) *KCLEntities {
	return &KCLEntities{Project: "acme", Env: "prod", Workloads: []WorkloadEntity{{
		Name: "edge",
		Build: BuildConfigEntity{Type: "shell", Shell: &ShellBuild{Cmd: "true"},
			Outputs: []BuildOutput{{Path: "dist/functions.tgz", KeepCopy: keep}}},
		Runtime: RuntimeEntity{Type: RuntimeExternal, External: &deploytarget.ExternalRuntime{
			Deploy: []string{"supabase", "functions", "deploy"}, Irreversible: irreversible,
		}},
	}}}
}

// cutWithFile builds release version in dir the way a cut does: the bundle
// written with content, harvested, its copy kept, the release recorded.
func cutWithFile(t *testing.T, dir, version, content string, entities *KCLEntities, hosted bool) (release.Release, string) {
	t.Helper()
	writeArtifactFixture(t, filepath.Join(dir, "dist", "functions.tgz"), content)
	ctx := context.Background()
	artifacts, missing, err := harvestDeclaredOutputs(ctx, dir, entities, nil)
	if err != nil || len(missing) > 0 {
		t.Fatalf("harvest: %v, missing %v", err, missing)
	}
	var log bytes.Buffer
	keepReleaseFileCopies(ctx, fileCopyCut{ProjectDir: dir, Env: "prod", Version: version, Entities: entities, Hosted: hosted, Log: &log}, artifacts)
	r := release.Release{Version: version, Project: "acme", Artifacts: artifacts}
	if err := testCutRelease(t, dir, r); err != nil {
		t.Fatalf("cut %s: %v", version, err)
	}
	return r, log.String()
}

// hookFile runs edge's deploy hook as a deploy of version from dir does, and
// returns the bytes of FORGE_ARTIFACT_FILE the hook was handed ("" for none),
// and what the deploy warned.
func hookFile(t *testing.T, dir, version string, entities *KCLEntities) (string, string) {
	t.Helper()
	groups, err := buildDeployGroupsForEnv("prod", entities, "acme", version, false)
	if err != nil {
		t.Fatal(err)
	}
	spec := groups[0].Services[0].External
	spec.ProjectDir = dir
	var warn bytes.Buffer
	reader := func(ctx context.Context, v string) (*release.Release, error) {
		return testReleases(t, dir).Get(ctx, v)
	}
	stampExternalRelease(kclrender.WithRelease(context.Background(), version), entities, groups, reader, true, &warn)
	hooks := &verifyHooks{}
	if err := (deploytarget.ExternalHooks{Runner: hooks, Stderr: io.Discard}).Deploy(context.Background(), *spec, deploytarget.ExternalStatus{}); err != nil {
		t.Fatalf("deploy hook: %v", err)
	}
	file := hooks.env["edge:"+deploytarget.HookDeploy]["FORGE_ARTIFACT_FILE"]
	if file == "" {
		return "", warn.String()
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("FORGE_ARTIFACT_FILE %s: %v", file, err)
	}
	if filepath.Base(file) != "functions.tgz" {
		t.Errorf("FORGE_ARTIFACT_FILE = %s, want the file under its own name", file)
	}
	return string(data), warn.String()
}

// THE ROLLBACK GAP: v1 and v2 were cut from one checkout, which now holds
// v2's bundle; a CLEAN checkout of the same project that never built either
// deploys v1 (BEHIND). Before forge kept copies the hook got no file at all.
// Now it gets v1's exact bytes, from this machine's ledger, by hash.
func TestBehindDeployFromACleanCheckout_HandsTheHookTheReleasesBytes(t *testing.T) {
	built := newLedgerTestProject(t, "acme")
	entities := fileCopyEntities("", nil)
	v1, log := cutWithFile(t, built, "v1", "bundle of v1", entities, false)
	if c := v1.Artifacts["edge/dist/functions.tgz"].Copy; c == nil || c.Store != release.FileCopyMachine {
		t.Fatalf("v1's bundle copy = %+v, want one in this machine's ledger", c)
	}
	if !strings.Contains(log, "edge/dist/functions.tgz: copy kept in this machine's ledger") {
		t.Errorf("the cut does not say where the copy went:\n%s", log)
	}
	cutWithFile(t, built, "v2", "bundle of v2", entities, false)

	clean := t.TempDir() // same project (name), same machine, no build
	got, warned := hookFile(t, clean, "v1", entities)
	if got != "bundle of v1" {
		t.Fatalf("a rollback to v1 from a clean checkout handed the hook %q, want v1's bundle (warned %q)", got, warned)
	}
	if !strings.Contains(warned, "release's copy from this machine's ledger") {
		t.Errorf("the deploy does not say the file came from forge's copy: %q", warned)
	}
	// The checkout that built v2 still hands its own file for v2, and v1's
	// copy for v1: never the checkout's bytes under another release's name.
	if got, _ := hookFile(t, built, "v2", entities); got != "bundle of v2" {
		t.Errorf("v2 from the checkout that built it = %q", got)
	}
	if got, _ := hookFile(t, built, "v1", entities); got != "bundle of v1" {
		t.Errorf("v1 from a checkout holding v2's bundle = %q, want v1's", got)
	}
}

// A control-plane env keeps its copy in the platform registry, so a deploy
// on ANOTHER machine (another ledger home: a CI runner) gets the bytes too —
// by the recorded ref, and, when the control plane did not return the ref
// (one that does not store it yet), by the repository the cut pushes to.
func TestBehindDeployOnAnotherMachine_FetchesTheRegistryCopy(t *testing.T) {
	for _, reason := range []string{"", "App Store Connect refuses a build number it has seen"} {
		t.Run(emptyAsNone(reason), func(t *testing.T) {
			testRegistryCopyOnAnotherMachine(t, reason)
		})
	}
}

func testRegistryCopyOnAnotherMachine(t *testing.T, irreversible string) {
	t.Helper()
	reg := ocitest.New(t, nil)
	base := reg.Host() + "/org-1/acme"
	prev := fileCopyRegistryBase
	fileCopyRegistryBase = func(context.Context, string, *KCLEntities) (string, error) { return base, nil }
	t.Cleanup(func() { fileCopyRegistryBase = prev })

	built := newLedgerTestProject(t, "acme")
	entities := fileCopyEntities(irreversible, nil)
	entities.ControlPlane = &ControlPlaneEntity{Endpoint: "https://cp.example.test", RegistryHost: reg.Host()}
	v1, _ := cutWithFile(t, built, "v1", "bundle of v1", entities, true)
	c := v1.Artifacts["edge/dist/functions.tgz"].Copy
	repo, _, ok := c.SplitRef()
	if c == nil || c.Store != release.FileCopyRegistry || !ok || repo != base+"/edge-files" {
		t.Fatalf("v1's bundle copy = %+v, want a registry ref under %s/edge-files", c, base)
	}
	if tags := reg.Tags("org-1/acme/edge-files"); len(tags) != 1 || tags[0] != "v1" {
		t.Errorf("tags = %v, want the release version", tags)
	}
	v2, _ := cutWithFile(t, built, "v2", "bundle of v2", entities, true)

	// Another machine: its own ledger (holding the releases, as a control
	// plane serves them) and none of their bytes.
	other := t.TempDir()
	useLedgerHome(t, t.TempDir())
	if err := testCutRelease(t, other, v1); err != nil {
		t.Fatal(err)
	}
	if got, warned := hookFile(t, other, "v1", entities); got != "bundle of v1" {
		t.Fatalf("another machine's rollback to v1 handed %q (warned %q)", got, warned)
	}

	// The control plane returned no copy record: the deploy looks where the
	// cut pushes, and the bytes are verified against the release's hash.
	useLedgerHome(t, t.TempDir())
	a := v2.Artifacts["edge/dist/functions.tgz"]
	a.Copy = nil
	v2.Artifacts["edge/dist/functions.tgz"] = a
	if err := testCutRelease(t, other, v2); err != nil {
		t.Fatal(err)
	}
	if got, warned := hookFile(t, other, "v2", entities); got != "bundle of v2" {
		t.Fatalf("a release without its copy record handed %q (warned %q)", got, warned)
	}
}

// A registry that refuses the copy does not refuse the cut: the copy falls
// back to this machine, the cut names the fix, and the release says why.
func TestKeepReleaseFileCopies_ARegistryRefusalFallsBackToThisMachine(t *testing.T) {
	prevBase, prevPush := fileCopyRegistryBase, fileCopyRegistryPush
	fileCopyRegistryBase = func(context.Context, string, *KCLEntities) (string, error) { return "registry.example/org/acme", nil }
	fileCopyRegistryPush = func(context.Context, string, deploytarget.FileCopySource) (string, error) {
		return "", errors.New("PUT manifest: MANIFEST_INVALID: manifest invalid")
	}
	t.Cleanup(func() { fileCopyRegistryBase, fileCopyRegistryPush = prevBase, prevPush })

	dir := newLedgerTestProject(t, "acme")
	entities := fileCopyEntities("", nil)
	entities.ControlPlane = &ControlPlaneEntity{Endpoint: "https://cp.example.test"}
	r, log := cutWithFile(t, dir, "v1", "bundle", entities, true)
	c := r.Artifacts["edge/dist/functions.tgz"].Copy
	if c == nil || c.Store != release.FileCopyMachine || !strings.Contains(c.Reason, "MANIFEST_INVALID") {
		t.Fatalf("copy = %+v, want this machine's ledger with the registry's refusal as reason", c)
	}
	for _, want := range []string{"does not accept an OCI artifact that is not an image", "keep_copy = False", "uri_cmd"} {
		if !strings.Contains(log, want) {
			t.Errorf("the cut's warning does not name %q:\n%s", want, log)
		}
	}
	if got, _ := hookFile(t, t.TempDir(), "v1", entities); got != "bundle" {
		t.Errorf("the fallback copy was not handed to the hook: %q", got)
	}
}

// No copy is kept for an output whose pipeline publishes it (keep_copy =
// False), including irreversible workloads; the release says why, and a
// later deploy's warning repeats it.
func TestKeepReleaseFileCopies_KeepsNoneWhereNoneIsWanted(t *testing.T) {
	no := false
	for name, c := range map[string]struct {
		entities *KCLEntities
		why      string
	}{
		"keep_copy = False":    {fileCopyEntities("", &no), "keep_copy = False"},
		"irreversible opt-out": {fileCopyEntities("App Store Connect refuses a build number it has seen", &no), "keep_copy = False"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := newLedgerTestProject(t, "acme")
			r, _ := cutWithFile(t, dir, "v1", "bundle", c.entities, false)
			cp := r.Artifacts["edge/dist/functions.tgz"].Copy
			if cp == nil || cp.Store != release.FileCopyNone || !strings.Contains(cp.Reason, c.why) {
				t.Fatalf("copy = %+v, want none because %s", cp, c.why)
			}
			got, warned := hookFile(t, t.TempDir(), "v1", c.entities)
			if got != "" || !strings.Contains(warned, "kept no copy of it") || !strings.Contains(warned, c.why) {
				t.Errorf("hook got %q; warned %q, want the reason", got, warned)
			}
		})
	}
}
