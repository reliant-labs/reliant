package cli

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/sbom"
	"github.com/reliant-labs/forge/pkg/release"
)

// declaredCmdCall is one version_cmd / uri_cmd the fake runner was asked to
// run.
type declaredCmdCall struct {
	dir  string
	env  []string
	argv []string
}

// fakeDeclaredOutputCmds replaces the version/uri command runner for the
// test: print maps argv[0] to what the command prints (or fails with). It
// mutates a package var, so the test must not be parallel.
func fakeDeclaredOutputCmds(t *testing.T, print map[string]string, fail map[string]error) *[]declaredCmdCall {
	t.Helper()
	var calls []declaredCmdCall
	prev := declaredOutputCmdRunner
	declaredOutputCmdRunner = func(_ context.Context, dir string, env, argv []string) ([]byte, error) {
		calls = append(calls, declaredCmdCall{dir: dir, env: env, argv: argv})
		if err := fail[argv[0]]; err != nil {
			return nil, err
		}
		return []byte(print[argv[0]]), nil
	}
	t.Cleanup(func() { declaredOutputCmdRunner = prev })
	return &calls
}

// A declared output's version_cmd and uri_cmd give the file the identity a
// non-image artifact is asked for by — a build number, a store URL — and they
// run only when a release is cut.
func TestHarvestDeclaredOutputs_StampsVersionAndURIAtTheCut(t *testing.T) {
	project := t.TempDir()
	writeArtifactFixture(t, filepath.Join(project, "ios", "build", "Acme.ipa"), "ipa-bytes")
	writeArtifactFixture(t, filepath.Join(project, "ios", "build", "notes.txt"), "notes")
	entities := &KCLEntities{Workloads: []WorkloadEntity{
		filesOnlyShell("ios-app", "ios",
			BuildOutput{
				Path:       "build/*.ipa",
				VersionCmd: []string{"agvtool", "what-version", "-terse"},
				URICmd:     []string{"./testflight-url.sh"},
			},
			// No commands: keeps its path as its version.
			BuildOutput{Path: "build/notes.txt"},
		),
	}}
	calls := fakeDeclaredOutputCmds(t, map[string]string{
		"agvtool":             "1234\n",
		"./testflight-url.sh": "https://appstoreconnect.apple.com/apps/1/testflight/ios/1234\n",
	}, nil)

	// A plain build records nothing, so runs nothing.
	plain, _, err := harvestDeclaredOutputs(context.Background(), project, entities, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 0 {
		t.Fatalf("a plain build ran %d declared output command(s): %+v", len(*calls), *calls)
	}
	if got := plain["ios-app/build/Acme.ipa"]; got.Version != "build/Acme.ipa" || got.URI != "" {
		t.Fatalf("plain build artifact %+v, want the path as its version and no URI", got)
	}

	got, missing, err := harvestDeclaredOutputs(context.Background(), project, entities, &declaredOutputStamp{Env: "prod", Release: "v1.4.0"})
	if err != nil || len(missing) != 0 {
		t.Fatalf("harvest: %v; missing %v", err, missing)
	}
	ipa := got["ios-app/build/Acme.ipa"]
	want := release.Artifact{
		Kind: release.KindFile, Mode: release.ModeShared,
		Version:   "1234",
		URI:       "https://appstoreconnect.apple.com/apps/1/testflight/ios/1234",
		Integrity: sha256Hex(t, "ipa-bytes"), Size: int64(len("ipa-bytes")),
	}
	if !reflect.DeepEqual(ipa, want) {
		t.Fatalf("stamped artifact %+v, want %+v", ipa, want)
	}
	if err := ipa.Validate("ios-app/build/Acme.ipa"); err != nil {
		t.Fatalf("stamped artifact does not validate: %v", err)
	}
	if notes := got["ios-app/build/notes.txt"]; notes.Version != "build/notes.txt" || notes.URI != "" {
		t.Errorf("an output with no commands was stamped: %+v", notes)
	}

	if len(*calls) != 2 {
		t.Fatalf("ran %d command(s), want version_cmd and uri_cmd once each: %+v", len(*calls), *calls)
	}
	for _, c := range *calls {
		if c.dir != filepath.Join(project, "ios") {
			t.Errorf("%v ran in %s, want the build's working directory", c.argv, c.dir)
		}
		for name, value := range map[string]string{
			"FORGE_RELEASE":          "v1.4.0",
			"FORGE_ENV":              "prod",
			"FORGE_WORKLOAD":         "ios-app",
			"FORGE_OUTPUT_PATH":      "build/Acme.ipa",
			"FORGE_OUTPUT_FILE":      filepath.Join(project, "ios", "build", "Acme.ipa"),
			"FORGE_OUTPUT_INTEGRITY": sha256Hex(t, "ipa-bytes"),
		} {
			if got, _ := envValue(c.env, name); got != value {
				t.Errorf("%v: %s = %q, want %q", c.argv, name, got, value)
			}
		}
	}
	if !slices.Equal((*calls)[0].argv, []string{"agvtool", "what-version", "-terse"}) {
		t.Errorf("version_cmd ran as %v", (*calls)[0].argv)
	}
}

// A command that fails, prints nothing or prints several lines refuses the
// cut: the author declared the file has a version, and a release recorded
// without it is one nothing could address.
func TestHarvestDeclaredOutputs_RefusesAVersionItCannotRead(t *testing.T) {
	project := t.TempDir()
	writeArtifactFixture(t, filepath.Join(project, "dist", "bundle.tgz"), "bundle")
	for _, tc := range []struct {
		name  string
		print string
		fail  error
		says  string
	}{
		{"fails", "", errors.New("exit status 3: no project here"), "no project here"},
		{"prints nothing", "  \n", nil, "printed nothing"},
		{"prints two lines", "1\n2\n", nil, "printed 2 lines"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeDeclaredOutputCmds(t, map[string]string{"version": tc.print}, map[string]error{"version": tc.fail})
			entities := &KCLEntities{Workloads: []WorkloadEntity{
				filesOnlyShell("edge", "", BuildOutput{Path: "dist/bundle.tgz", VersionCmd: []string{"version"}}),
			}}
			_, _, err := harvestDeclaredOutputs(context.Background(), project, entities, &declaredOutputStamp{Env: "prod", Release: "v1"})
			if err == nil || !strings.Contains(err.Error(), tc.says) || !strings.Contains(err.Error(), "edge") || !strings.Contains(err.Error(), "version_cmd") {
				t.Fatalf("err = %v, want a refusal naming the workload, version_cmd and %q", err, tc.says)
			}
		})
	}
}

// The real runner: argv exec'd with no shell, in the build's directory, with
// the FORGE_OUTPUT_* variables in its environment.
func TestDeclaredOutputCmdRunner_RunsTheCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	dir := t.TempDir()
	out, err := declaredOutputCmdRunner(context.Background(), dir, []string{"FORGE_OUTPUT_PATH=dist/a.tgz"},
		[]string{"sh", "-c", `printf '%s@%s' "$FORGE_OUTPUT_PATH" "$(basename "$PWD")"`})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(out), "dist/a.tgz@"+filepath.Base(dir); got != want {
		t.Fatalf("printed %q, want %q", got, want)
	}
	_, err = declaredOutputCmdRunner(context.Background(), dir, nil, []string{"sh", "-c", "echo boom >&2; exit 4"})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v, want the command's stderr", err)
	}
}

// A declared output's SBOM target is the file in the build's working
// directory — not a build-only binary's path under the output directory,
// which is where every file artifact used to be looked for.
func TestPlanReleaseSBOMTargets_DescribesADeclaredOutputWhereTheBuildWroteIt(t *testing.T) {
	project := t.TempDir()
	writeArtifactFixture(t, filepath.Join(project, "tools", "cli", "dist", "acme.tar.gz"), "archive")
	writeArtifactFixture(t, filepath.Join(project, "ios", "build", "Acme.ipa"), "ipa")
	writeArtifactFixture(t, filepath.Join(project, "ios", "build", "sbom.cdx.json"), string(cdxDoc("Acme", "1234", "00000000-0000-0000-0000-000000000001")))
	entities := &KCLEntities{Workloads: []WorkloadEntity{
		filesOnlyShell("acme-cli", "tools/cli", BuildOutput{Path: "dist/acme.tar.gz"}),
		filesOnlyShell("ios-app", "ios", BuildOutput{Path: "build/Acme.ipa", SBOMFrom: "build/sbom.cdx.json"}),
		filesOnlyShell("broken", "", BuildOutput{Path: "dist/x.bin", SBOMFrom: "dist/missing.json"}),
	}}
	writeArtifactFixture(t, filepath.Join(project, "dist", "x.bin"), "x")
	artifacts, _, err := harvestDeclaredOutputs(context.Background(), project, entities, nil)
	if err != nil {
		t.Fatal(err)
	}

	targets, refused := planReleaseSBOMTargets(context.Background(), sbomCut{ProjectDir: project, OutputDir: "bin", Entities: entities}, artifacts)
	byName := map[string]plannedSBOM{}
	for _, p := range targets {
		byName[p.name] = p
	}
	archive := byName["acme-cli/dist/acme.tar.gz"]
	if archive.provided != nil || archive.target.Kind != sbom.KindBinary || archive.target.Ref != filepath.Join(project, "tools", "cli", "dist", "acme.tar.gz") {
		t.Errorf("archive target %+v, want syft over the file the build wrote", archive.target)
	}
	ipa := byName["ios-app/build/Acme.ipa"]
	if ipa.provided == nil || !bytes.Contains(ipa.provided.data, []byte(`"Acme"`)) {
		t.Errorf("ipa planned %+v, want the SBOM its sbom_from names, recorded as provided", ipa)
	}
	if r, ok := refused["broken/dist/x.bin"]; !ok || r.Status != release.SBOMStatusUnavailable || !strings.Contains(r.Reason, "missing.json") {
		t.Errorf("an unreadable sbom_from: refused %+v, want unavailable naming the file", r)
	}
}

// A provided SBOM is stored in the machine ledger and recorded as
// ci-provided, beside syft's for the rest — and recorded even when the env
// turns generated SBOMs off: explicit evidence is never discarded.
func TestGenerateReleaseSBOMs_RecordsADeclaredOutputsProvidedSBOM(t *testing.T) {
	for _, off := range []bool{false, true} {
		t.Run(map[bool]string{false: "policy on", true: "policy off"}[off], func(t *testing.T) {
			dir := newLedgerTestProject(t, "sbomoutputs")
			fake := &cutSyft{}
			useFakeSyft(t, fake, t.TempDir())
			doc := cdxDoc("Acme", "1234", "00000000-0000-0000-0000-000000000002")
			writeArtifactFixture(t, filepath.Join(dir, "ios", "build", "Acme.ipa"), "ipa")
			writeArtifactFixture(t, filepath.Join(dir, "ios", "build", "sbom.cdx.json"), string(doc))
			entities := &KCLEntities{Workloads: []WorkloadEntity{
				filesOnlyShell("ios-app", "ios", BuildOutput{Path: "build/Acme.ipa", SBOMFrom: "build/sbom.cdx.json"}),
			}}
			if off {
				pol := release.DefaultDeliveryPolicy()
				pol.ProvenanceSBOM.Mode = release.DeliveryOff
				entities.DeliveryPolicy = &pol
			}
			artifacts, _, err := harvestDeclaredOutputs(context.Background(), dir, entities, nil)
			if err != nil {
				t.Fatal(err)
			}
			var warn bytes.Buffer
			generateReleaseSBOMs(context.Background(), sbomCut{ProjectDir: dir, Env: "prod", Version: "v1.0.0", Entities: entities}, artifacts, &warn)

			ref := artifacts["ios-app/build/Acme.ipa"].SBOM
			if ref == nil || ref.Status != release.SBOMStatusOK || ref.Source != release.SBOMSourceCIProvided || ref.Digest != sbom.Digest(doc) {
				t.Fatalf("SBOM %+v, want the provided document recorded ci-provided (warnings: %s)", ref, warn.String())
			}
			stored, err := testStore(t, dir).GetSBOM(ref.Digest)
			if err != nil || !bytes.Equal(stored, doc) {
				t.Fatalf("the machine ledger does not hold the provided SBOM verbatim: %v", err)
			}
			if calls := fake.calls(); len(calls) != 0 {
				t.Errorf("syft ran over %v for an output whose SBOM the build provided", calls)
			}
		})
	}
}

// A bundle of Deno source (Supabase Edge Functions) whose files import npm:
// specifiers inline, with no deno.lock: syft's SBOM of the bundle lists none
// of those packages. The cut records the SBOM with a coverage note naming the
// files, and warns, as `release record --sbom-source` does for a tree.
func TestGenerateReleaseSBOMs_NotesUnlockedDenoImportsInADeclaredOutput(t *testing.T) {
	dir := newLedgerTestProject(t, "sbomdeno")
	fake := &cutSyft{}
	useFakeSyft(t, fake, t.TempDir())
	writeArtifactFixture(t, filepath.Join(dir, "supabase", "functions", "hello", "index.ts"),
		"import postgres from \"npm:postgres@3.4.5\";\nDeno.serve(() => new Response(\"hi\"));\n")
	writeArtifactFixture(t, filepath.Join(dir, "supabase", "dist", "functions.tar.gz"), "bundle")
	entities := &KCLEntities{Workloads: []WorkloadEntity{
		filesOnlyShell("functions", "supabase", BuildOutput{Path: "dist/functions.tar.gz"}),
	}}
	artifacts, _, err := harvestDeclaredOutputs(context.Background(), dir, entities, nil)
	if err != nil {
		t.Fatal(err)
	}
	var name string
	for n := range artifacts {
		name = n
	}
	var warn bytes.Buffer
	generateReleaseSBOMs(context.Background(), sbomCut{ProjectDir: dir, Env: "prod", Version: "v1.0.0", Entities: entities}, artifacts, &warn)

	ref := artifacts[name].SBOM
	if ref == nil || ref.Status != release.SBOMStatusOK || !strings.Contains(ref.Coverage, "functions/hello/index.ts") {
		t.Fatalf("SBOM of %s = %+v, want ok with a note naming the unlocked Deno file (warnings: %s)", name, ref, warn.String())
	}
	if !strings.Contains(warn.String(), "is incomplete") {
		t.Errorf("no warning: %s", warn.String())
	}

}

// Review of #3670 [B1]: the declared output's SBOM is syft over the bundle
// file alone, so a deno.lock beside the source, which the bundle does not
// carry, adds no package to it. It must not clear the coverage note: the
// note stays, and says why, with the bundle unchanged.
func TestGenerateReleaseSBOMs_ASourceDenoLockDoesNotClearADeclaredOutputsNote(t *testing.T) {
	dir := newLedgerTestProject(t, "sbomdenolock")
	fake := &cutSyft{}
	useFakeSyft(t, fake, t.TempDir())
	writeArtifactFixture(t, filepath.Join(dir, "supabase", "functions", "hello", "index.ts"),
		"import postgres from \"npm:postgres@3.4.5\";\nDeno.serve(() => new Response(\"hi\"));\n")
	writeArtifactFixture(t, filepath.Join(dir, "supabase", "functions", "hello", "deno.lock"), `{"version":"4"}`)
	writeArtifactFixture(t, filepath.Join(dir, "supabase", "deno.lock"), `{"version":"4"}`)
	writeArtifactFixture(t, filepath.Join(dir, "supabase", "dist", "functions.tar.gz"), "bundle")
	entities := &KCLEntities{Workloads: []WorkloadEntity{
		filesOnlyShell("functions", "supabase", BuildOutput{Path: "dist/functions.tar.gz"}),
	}}
	artifacts, _, err := harvestDeclaredOutputs(context.Background(), dir, entities, nil)
	if err != nil {
		t.Fatal(err)
	}
	var name string
	for n := range artifacts {
		name = n
	}
	var warn bytes.Buffer
	generateReleaseSBOMs(context.Background(), sbomCut{ProjectDir: dir, Env: "prod", Version: "v1.0.0", Entities: entities}, artifacts, &warn)

	ref := artifacts[name].SBOM
	if ref == nil || ref.Status != release.SBOMStatusOK || !strings.Contains(ref.Coverage, "functions/hello/index.ts") || !strings.Contains(ref.Coverage, "deno.lock beside the source is not part of it") {
		t.Fatalf("SBOM of %s = %+v, want ok with the note kept: a source deno.lock is not in the bundle's SBOM (warnings: %s)", name, ref, warn.String())
	}
	if !strings.Contains(warn.String(), "is incomplete") {
		t.Errorf("no warning: %s", warn.String())
	}
}
