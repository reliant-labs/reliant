package cli

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
)

// polyglotRepo is a repo forge did not build: a Dockerfile'd API, a Supabase
// project, an iOS app and a web frontend, each in its own directory, plus
// directories that are never units.
func polyglotRepo(t *testing.T) string {
	t.Helper()
	return writeAppTree(t, map[string]string{
		"api/Dockerfile":              "FROM node:20-slim\nWORKDIR /app\nCOPY . .\nEXPOSE 8080\nCMD [\"node\", \"index.js\"]\n",
		"api/index.js":                "require('http').createServer((q, r) => r.end('ok')).listen(8080);\n",
		"supabase/config.toml":        "project_id = \"shop\"\n",
		"supabase/functions/hi/x.ts":  "Deno.serve(() => new Response('hi'));\n",
		"ios/Package.swift":           "// swift-tools-version:5.9\n",
		"web/package.json":            `{"name":"web","scripts":{"build":"vite build"}}`,
		"docs/README.md":              "# docs\n",
		"node_modules/x/package.json": `{"name":"x"}`,
		".github/workflows/ci.yml":    "on: push\n",
	})
}

// treeFiles lists every regular file under root, slash-separated, sorted.
func treeFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	if err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		out = append(out, filepath.ToSlash(rel))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

// runProjectNew runs `forge -C dir project new <args>` through the command
// tree, flags and all.
func runProjectNew(t *testing.T, dir string, args ...string) error {
	t.Helper()
	t.Cleanup(func() { _ = cmdutil.SetProjectDir("") })
	root := newTestRootCmd(t)
	root.SetArgs(append([]string{"-C", dir, "project", "new", "--path", dir}, args...))
	return root.Execute()
}

// --kind observe writes the env documents and nothing else, one per --envs
// env, each naming every build unit as a record-only workload; `forge obs
// init` then finds them (and writes nothing), and `forge release record`
// admits a record into them.
func TestNewObserve_WritesOnlyEnvDocumentsThatObsInitAndRecordRead(t *testing.T) {
	root := polyglotRepo(t)
	before := treeFiles(t, root)
	if err := runProjectNew(t, root, "--in-place", "--kind", "observe", "--name", "shop", "--envs", "staging,prod"); err != nil {
		t.Fatal(err)
	}
	var added []string
	for _, f := range treeFiles(t, root) {
		if !slices.Contains(before, f) {
			added = append(added, f)
		}
	}
	if want := []string{"deploy/envs/prod.yaml", "deploy/envs/staging.yaml"}; !slices.Equal(added, want) {
		t.Fatalf("--kind observe wrote %v, want only %v", added, want)
	}
	doc, err := os.ReadFile(filepath.Join(root, "deploy", "envs", "prod.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"written by `forge project new --kind observe`", `project: "shop"`, "token_from_control_plane: true",
		`- name: "api"`, `- name: "supabase"`, `- name: "ios"`, `- name: "web"`, "runtime: {type: external}"} {
		if !strings.Contains(string(doc), want) {
			t.Errorf("prod.yaml lacks %q:\n%s", want, doc)
		}
	}
	if strings.Contains(string(doc), "node_modules") || strings.Contains(string(doc), `"docs"`) {
		t.Errorf("prod.yaml names a directory that is no build unit:\n%s", doc)
	}

	// obs init, with no args and no forge.yaml, finds both envs and their
	// project in the documents, and declares neither again.
	envs, err := initEnvs(nil, nil, root)
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(envs)
	if !slices.Equal(envs, []string{"prod", "staging"}) {
		t.Fatalf("obs init envs = %v, want [prod staging]", envs)
	}
	decls, err := initDeclarations(root, nil, envs)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range decls {
		if d.source != envDeclDocument || d.document.Project != "shop" || d.document.Monitoring == nil || !d.document.Monitoring.Enabled {
			t.Errorf("obs init reads env %s as %+v, want the env document of project shop with monitoring on", d.env, d)
		}
	}
	if p := envDocumentsProject(root); p != "shop" {
		t.Errorf("project from the documents = %q, want shop", p)
	}

	// release record admits a record into the env: every workload external.
	if _, err := admitDeclaredEnv(t.Context(), root, "prod"); err != nil {
		t.Errorf("release record refuses the env --kind observe declared: %v", err)
	}
}

// An env something already declares is kept: a document (rewritten only
// with --force), deploy/kcl, forge.yaml's `envs:`.
func TestNewObserve_KeepsDeclaredEnvs(t *testing.T) {
	root := writeAppTree(t, map[string]string{
		"Dockerfile":                "FROM scratch\n",
		"deploy/envs/prod.yaml":     "apiVersion: forge.dev/env/v1\nproject: shop\nenv: prod\ncontrol_plane: {}\nobservability: {destination: {token_from_control_plane: true}}\n",
		"deploy/kcl/staging/main.k": "# staging, forge's\n",
	})
	mine, _ := os.ReadFile(filepath.Join(root, "deploy", "envs", "prod.yaml"))
	in := newObserveInput{projectPath: root, inPlace: true, envs: []string{"staging", "prod"}}
	if err := runNewObserve(in); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "deploy", "envs", "prod.yaml")); string(got) != string(mine) {
		t.Errorf("an existing env document was rewritten without --force:\n%s", got)
	}
	if fileExists(filepath.Join(root, "deploy", "envs", "staging.yaml")) {
		t.Error("an env deploy/kcl declares got an env document too (declared twice)")
	}
	in.force = true
	if err := runNewObserve(in); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(root, "deploy", "envs", "prod.yaml"))
	if !strings.Contains(string(got), "--kind observe") || !strings.Contains(string(got), `project: "shop"`) {
		t.Errorf("--force did not rewrite the env document (keeping its project):\n%s", got)
	}
	if fileExists(filepath.Join(root, "deploy", "envs", "staging.yaml")) {
		t.Error("--force wrote a document for an env deploy/kcl declares")
	}
}

func TestNewObserve_RefusesAndDryRuns(t *testing.T) {
	root := polyglotRepo(t)
	before := treeFiles(t, root)
	err := runNewObserve(newObserveInput{projectPath: root, envs: []string{"prod"}})
	if err == nil || !strings.Contains(err.Error(), "--in-place") {
		t.Fatalf("without --in-place: %v, want a refusal naming --in-place", err)
	}
	if err := runNewObserve(newObserveInput{projectPath: root, projectName: "shop", inPlace: true, dryRun: true, envs: []string{"prod"}}); err != nil {
		t.Fatal(err)
	}
	if err := runNewObserve(newObserveInput{projectPath: root, inPlace: true, projectName: "Not_A_Name", envs: []string{"prod"}}); err == nil {
		t.Error("an invalid --name was accepted")
	}
	if after := treeFiles(t, root); !slices.Equal(before, after) {
		t.Errorf("a refusal or a dry run wrote files: %v", after)
	}
	if err := runProjectNew(t, root, "--in-place", "--kind", "observe", "--claimable"); err == nil || !strings.Contains(err.Error(), "--claimable") {
		t.Errorf("--claimable with --kind observe: %v, want a refusal", err)
	}
}

func TestResolveKindEnvs(t *testing.T) {
	if got, err := resolveKindEnvs(false, nil, "observe"); err != nil || !slices.Equal(got, []string{"prod"}) {
		t.Errorf("default = %v, %v; want [prod]", got, err)
	}
	if got, err := resolveKindEnvs(true, []string{"Staging", "prod", "prod"}, "any"); err != nil || !slices.Equal(got, []string{"staging", "prod"}) {
		t.Errorf("staging,prod = %v, %v", got, err)
	}
	if _, err := resolveKindEnvs(true, []string{"eu_west"}, "observe"); err == nil {
		t.Error("an env name that is no DNS label was accepted")
	}
	// A service project's --envs still requires dev.
	if _, err := resolveNewEnvs(true, []string{"prod"}, "", false); err == nil {
		t.Error("a service project's --envs prod (no dev) was accepted")
	}
	if got, err := resolveNewEnvs(true, []string{"prod"}, "observe", false); err != nil || got != nil {
		t.Errorf("--kind observe --envs prod reached the service resolution: %v, %v", got, err)
	}
}

func TestObserveNextStepsArePasteable(t *testing.T) {
	root := polyglotRepo(t)
	plan := []observeEnv{{env: "staging"}, {env: "prod"}}
	lines := observeNextSteps(root, plan, kindWriteCommand(projectKindObserve, "shop", root, "", []string{"staging", "prod"}, false, false))
	want := map[string]bool{"project new": false, "login": false, "obs init": false, "release record": false, "obs check": false, "skill load": false}
	for _, line := range lines {
		for _, args := range pasteableInvocations(line, Name()) {
			if path := resolvePasteable(t, args); path != "" {
				if _, ok := want[path]; ok {
					want[path] = true
				}
			}
		}
	}
	for cmd, seen := range want {
		if !seen {
			t.Errorf("observe next steps never name `%s`:\n%s", cmd, strings.Join(lines, "\n"))
		}
	}
	all := strings.Join(lines, "\n")
	if !strings.Contains(all, "obs init staging prod") || !strings.Contains(all, "--env prod") {
		t.Errorf("next steps do not name the envs:\n%s", all)
	}
	if !strings.Contains(all, "FORGE_CONTROL_PLANE_TOKEN: ${{ secrets.FORGE_CONTROL_PLANE_TOKEN }}") {
		t.Errorf("a repo with .github/workflows gets no GitHub Actions recipe:\n%s", all)
	}
	// An env deploy/kcl declares is not one obs init takes.
	lines = observeNextSteps(root, []observeEnv{{env: "staging", inKCL: true, keptBy: "deploy/kcl"}, {env: "prod"}}, "")
	if all := strings.Join(lines, "\n"); strings.Contains(all, "obs init staging") {
		t.Errorf("next steps send a deploy/kcl env to obs init:\n%s", all)
	}
}

// A dry run's "write these files" command is the dry run itself without
// --dry-run: pasting it must write what was shown. It once dropped --name
// and --envs, so the paste wrote a prod-only document under the directory's
// name.
func TestKindDryRunWriteCommandKeepsTargetAndHarness(t *testing.T) {
	for _, kind := range []string{"observe", "app", "any"} {
		for _, explicitHarness := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/harness=%t", kind, explicitHarness), func(t *testing.T) {
				parent := polyglotRepo(t)
				target := filepath.Join(parent, "app's $workspace")
				if err := os.MkdirAll(target, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(target, "Dockerfile"), []byte("FROM scratch\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				args := []string{"--in-place", "--kind", kind, "--name", "shop", "--path", target, "--dry-run"}
				if explicitHarness {
					args = append(args, "--harness", "claude")
				}
				out := captureStdout(t, func() {
					if err := runProjectNew(t, parent, args...); err != nil {
						t.Fatal(err)
					}
				})
				// The resolved destination must be one shell word even with an
				// apostrophe, whitespace and shell expansion characters.
				want := Name() + " project new --in-place --kind " + kind + " --name shop --path '" + parent + string(filepath.Separator) + "app'\\''s $workspace'"
				if explicitHarness {
					want += " --harness claude"
				}
				if kind != "app" {
					want += " --envs prod"
				}
				if !strings.Contains(out, want+"\n") {
					t.Fatalf("dry run does not print %q:\n%s", want, out)
				}
			})
		}
	}
}

func TestKindDryRunWriteCommandKeepsTheFlags(t *testing.T) {
	root := polyglotRepo(t)
	out := captureStdout(t, func() {
		if err := runProjectNew(t, root, "--in-place", "--kind", "observe", "--name", "shop", "--envs", "staging,prod", "--dry-run"); err != nil {
			t.Fatal(err)
		}
	})
	want := Name() + " project new --in-place --kind observe --name shop --path " + shellWord(root) + " --envs staging,prod\n"
	if !strings.Contains(out, want) {
		t.Fatalf("observe dry run does not print %q:\n%s", want, out)
	}
	out = captureStdout(t, func() {
		if err := runProjectNew(t, root, "--in-place", "--kind", "any", "--name", "shop", "--envs", "dev,prod", "--dry-run"); err != nil {
			t.Fatal(err)
		}
	})
	if want := Name() + " project new --in-place --kind any --name shop --path " + shellWord(root) + " --envs dev,prod\n"; !strings.Contains(out, want) {
		t.Fatalf("any dry run does not print %q:\n%s", want, out)
	}
	if got := kindWriteCommand("app", "notes", "/tmp/notes", "claude", nil, true, true); got != Name()+" project new --in-place --kind app --name notes --path /tmp/notes --harness claude --force --claimable" {
		t.Errorf("app write command = %q", got)
	}
}
