package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/clientsymbols"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/symbolicate"
)

// The fixtures pkg/symbolicate's tests resolve, absolute: a test that
// changes directory still finds them.
var (
	testNDKLibrary = symbolicateFixture("ndk/libshop.so")
	testNDKAbort   = symbolicateFixture("ndk/abort.txt")
	testR8Mapping  = symbolicateFixture("android/obfuscated/mapping.txt")
	testSourceMap  = symbolicateFixture("js/index.android.bundle.map")
)

func symbolicateFixture(rel string) string {
	p, err := filepath.Abs(filepath.Join("..", "..", "pkg", "symbolicate", "testdata", filepath.FromSlash(rel)))
	if err != nil {
		panic(err)
	}
	return p
}

// androidBuild lays out what `./gradlew :app:bundleRelease` leaves in an
// Android app's build directory, under project/android, and returns the
// workload declaring it: the bundle it ships (whose version_cmd prints the
// versionCode), the R8 mapping and the unstripped native libraries.
func androidBuild(t *testing.T, project string, debug ...BuildOutput) WorkloadEntity {
	t.Helper()
	app := filepath.Join(project, "android", "app", "build")
	writeArtifactFixture(t, filepath.Join(app, "outputs", "bundle", "release", "app-release.aab"), "aab-bytes")
	copyTestFile(t, testR8Mapping, filepath.Join(app, "outputs", "mapping", "release", "mapping.txt"))
	copyTestFile(t, testNDKLibrary, filepath.Join(app, "intermediates", "merged_native_libs", "release", "out", "lib", "arm64-v8a", "libshop.so"))
	outputs := append([]BuildOutput{{
		Path: "app/build/outputs/bundle/release/app-release.aab", ClientApp: "shop-android",
		VersionCmd: []string{"./version-code.sh"},
	}}, debug...)
	return filesOnlyShell("android-app", "android", outputs...)
}

var (
	mappingOutput = BuildOutput{Path: "app/build/outputs/mapping/release/mapping.txt", Kind: symbolicate.KindMapping, ClientApp: "shop-android"}
	elfOutput     = BuildOutput{Path: "app/build/intermediates/merged_native_libs/release", Kind: symbolicate.KindELF, ClientApp: "shop-android"}
)

func copyTestFile(t *testing.T, from, to string) {
	t.Helper()
	data, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// A release cut files an app's declared debug outputs under the build its
// shipped output's version_cmd printed, exactly as `obs client-symbols
// upload` files them (a self-hosted env: .forge/client-symbols), and records
// only the shipped file in the release: a debug file is filed, not shipped.
func TestReleaseCut_FilesDeclaredDebugOutputsUnderTheShippedBuild(t *testing.T) {
	project := t.TempDir()
	entities := &KCLEntities{Workloads: []WorkloadEntity{androidBuild(t, project, mappingOutput, elfOutput)}}
	// Gradle includes stripped runtime dependencies beside the app's
	// unstripped library. A declared directory must behave like upload.
	copyTestFile(t, symbolicateFixture("ndk/stripped/libshop.so"), filepath.Join(project, "android", elfOutput.Path, "out", "lib", "arm64-v8a", "libc++_shared.so"))
	stubClientSymbols(t, entities)
	calls := fakeDeclaredOutputCmds(t, map[string]string{"./version-code.sh": "412\n"}, nil)

	declared, plan, err := cutDeclaredOutputs(context.Background(), project, "dev", "v1.4.0", entities)
	if err != nil {
		t.Fatal(err)
	}
	if len(declared) != 1 || declared["android-app/app/build/outputs/bundle/release/app-release.aab"].Version != "412" {
		t.Fatalf("the release records %+v, want only the bundle, at build 412", declared)
	}
	if len(*calls) != 1 {
		t.Errorf("ran %d command(s), want the bundle's version_cmd once: %+v", len(*calls), *calls)
	}
	if len(plan) != 1 || plan[0].App != "shop-android" || plan[0].Build != "412" || len(plan[0].Inputs) != 2 {
		t.Fatalf("plan = %+v", plan)
	}

	var out bytes.Buffer
	if err := fileReleaseClientSymbols(context.Background(), &out, project, "dev", entities, plan); err != nil {
		t.Fatalf("filing: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "Filed 2 debug file(s) of client app shop-android build 412 (local store)") {
		t.Errorf("output:\n%s", out.String())
	}
	b, ok, err := clientsymbols.ForEnv(project, "dev").Open("shop-android", "412")
	if err != nil || !ok {
		t.Fatalf("Open = %v, %v", ok, err)
	}
	// Before t.TempDir removes the files: Windows refuses to delete an open one.
	t.Cleanup(func() { _ = b.Close() })
	kinds := map[string]bool{}
	for _, f := range b.Manifest.Files {
		kinds[f.Kind] = true
	}
	if !kinds[symbolicate.KindMapping] || !kinds[symbolicate.KindELF] {
		t.Fatalf("filed %+v", b.Manifest.Files)
	}
	// What was filed resolves the app's native crash.
	text, err := os.ReadFile(testNDKAbort)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := symbolicate.ParseStack(string(text))
	if res := b.Symbolicate(st, "SIGABRT"); !res.Symbolicated || res.Stack.Frames[1].Function != "shop::Cart::total" {
		t.Errorf("the filed build does not resolve the crash: %+v", res)
	}
}

// A debug output with its own version_cmd is filed under what it prints,
// with no shipped output to take a build from.
func TestReleaseCut_DebugOutputsOwnVersion(t *testing.T) {
	project := t.TempDir()
	own := mappingOutput
	own.VersionCmd = []string{"./mapping-build.sh"}
	w := androidBuild(t, project, own)
	w.Build.Outputs = w.Build.Outputs[1:] // no shipped output
	entities := &KCLEntities{Workloads: []WorkloadEntity{w}}
	stubClientSymbols(t, entities)
	fakeDeclaredOutputCmds(t, map[string]string{"./mapping-build.sh": "57\n"}, nil)
	_, plan, err := cutDeclaredOutputs(context.Background(), project, "dev", "v1", entities)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 1 || plan[0].Build != "57" {
		t.Fatalf("plan = %+v", plan)
	}
}

// A hosted env's debug files go to the platform registry, keyed by app and
// build, as the upload command files them.
func TestReleaseCut_PushesDebugOutputsForAHostedEnv(t *testing.T) {
	project := t.TempDir()
	entities := hostedEntities(nil)
	entities.Workloads = []WorkloadEntity{androidBuild(t, project, mappingOutput)}
	stubClientSymbols(t, entities)
	fakeDeclaredOutputCmds(t, map[string]string{"./version-code.sh": "412\n"}, nil)
	prevBase, prevPush := clientSymbolsBase, clientSymbolsPush
	t.Cleanup(func() { clientSymbolsBase, clientSymbolsPush = prevBase, prevPush })
	clientSymbolsBase = func(context.Context, string, *KCLEntities) (string, error) { return "registry.example/org-1/shop", nil }
	var repo, tag string
	clientSymbolsPush = func(_ context.Context, r, tg string, _ map[string]string, layer []byte) (string, error) {
		repo, tag = r, tg
		return "sha256:" + strings.Repeat("7", 64), nil
	}
	_, plan, err := cutDeclaredOutputs(context.Background(), project, "prod", "v1.4.0", entities)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := fileReleaseClientSymbols(context.Background(), &out, project, "prod", entities, plan); err != nil {
		t.Fatalf("filing: %v", err)
	}
	if repo != "registry.example/org-1/shop/shop-handroid-symbols" || tag != "412" {
		t.Errorf("pushed %s:%s", repo, tag)
	}

	// The registry refusing it refuses the cut.
	clientSymbolsPush = func(context.Context, string, string, map[string]string, []byte) (string, error) {
		return "", errors.New("401 unauthorized")
	}
	if err := fileReleaseClientSymbols(context.Background(), &out, project, "prod", entities, plan); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("a refused push = %v, want the cut refused", err)
	}
}

// What a cut cannot file refuses it: a debug output with no build to file it
// under, one that matched no file, one that is not the kind it declares. A
// refusal files nothing.
func TestReleaseCut_RefusesADebugOutputItCannotFile(t *testing.T) {
	t.Run("no build", func(t *testing.T) {
		project := t.TempDir()
		w := androidBuild(t, project, mappingOutput)
		w.Build.Outputs[0].VersionCmd = nil // the shipped output prints no build
		entities := &KCLEntities{Workloads: []WorkloadEntity{w}}
		_, _, err := cutDeclaredOutputs(context.Background(), project, "dev", "v1", entities)
		if err == nil || !strings.Contains(err.Error(), "no build to file it under") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("matched nothing", func(t *testing.T) {
		project := t.TempDir()
		missing := elfOutput
		missing.Path = "app/build/intermediates/merged_native_libs/debug"
		entities := &KCLEntities{Workloads: []WorkloadEntity{androidBuild(t, project, missing)}}
		fakeDeclaredOutputCmds(t, map[string]string{"./version-code.sh": "412\n"}, nil)
		_, _, err := cutDeclaredOutputs(context.Background(), project, "dev", "v1", entities)
		if err == nil || !strings.Contains(err.Error(), "matched no file") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("wrong kind", func(t *testing.T) {
		project := t.TempDir()
		copyTestFile(t, testSourceMap, filepath.Join(project, "android", "app", "build", "index.android.bundle.map"))
		wrong := BuildOutput{Path: "app/build/index.android.bundle.map", Kind: symbolicate.KindMapping, ClientApp: "shop-android"}
		entities := &KCLEntities{Workloads: []WorkloadEntity{androidBuild(t, project, wrong)}}
		stubClientSymbols(t, entities)
		fakeDeclaredOutputCmds(t, map[string]string{"./version-code.sh": "412\n"}, nil)
		_, plan, err := cutDeclaredOutputs(context.Background(), project, "dev", "v1", entities)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err = fileReleaseClientSymbols(context.Background(), &out, project, "dev", entities, plan)
		if err == nil || !strings.Contains(err.Error(), "is a sourcemap file") {
			t.Fatalf("err = %v", err)
		}
		if _, ok, _ := clientsymbols.ForEnv(project, "dev").Open("shop-android", "412"); ok {
			t.Error("a refused build was filed")
		}
	})
}

// A plain build hashes no debug output into a release and files nothing: it
// records nothing.
func TestHarvestDeclaredOutputs_LeavesDebugFilesOutOfTheRelease(t *testing.T) {
	project := t.TempDir()
	entities := &KCLEntities{Workloads: []WorkloadEntity{androidBuild(t, project, mappingOutput, elfOutput)}}
	got, missing, err := harvestDeclaredOutputs(context.Background(), project, entities, nil)
	if err != nil || len(missing) != 0 {
		t.Fatalf("harvest: %v; missing %v", err, missing)
	}
	for key, art := range got {
		if art.Kind != release.KindFile || !strings.HasSuffix(key, ".aab") {
			t.Errorf("recorded %s (%+v): a debug file is not a release artifact", key, art)
		}
	}
}

// The cut files the debug outputs as its last refusable step: a cut of a
// declared env with a debug output records the release and files the build.
func TestReleaseCut_FilesDebugOutputsInTheCut(t *testing.T) {
	if testing.Short() {
		t.Skip("writes the on-disk release ledger for real; runs in task test")
	}
	dir := useTestLedger(t, t.TempDir())
	t.Chdir(dir)
	if err := WriteBuildState(dir, "staging", BuildState{
		Image: "demo", Tag: "v1.0.0", Pushed: true, PushedAt: nowRFC3339(), Digest: sha("a"),
	}); err != nil {
		t.Fatal(err)
	}
	entities := &KCLEntities{Workloads: []WorkloadEntity{androidBuild(t, dir, mappingOutput, elfOutput)}}
	stubClientSymbols(t, entities)
	fakeDeclaredOutputCmds(t, map[string]string{"./version-code.sh": "412\n"}, nil)
	cut, err := cutReleaseFromBuildState(context.Background(), dir, "staging", "v1.0.0", "", entities, buildOptions{run: runOptions{None: true}})
	if err != nil {
		t.Fatalf("cut: %v", err)
	}
	if cut.Files != 1 {
		t.Errorf("the release records %d file(s), want the bundle alone", cut.Files)
	}
	if _, ok, err := clientsymbols.ForEnv(dir, "staging").Open("shop-android", "412"); !ok || err != nil {
		t.Fatalf("the cut filed no debug files: %v %v", ok, err)
	}
}
