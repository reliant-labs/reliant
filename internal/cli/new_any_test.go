package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/generator"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// What --kind any reads off a polyglot repo: a unit per directory with a
// Dockerfile or a build manifest, the Dockerfile winning; directories that
// are no unit (docs/, node_modules/) are passed over.
func TestDetectUnits_Polyglot(t *testing.T) {
	units, _ := detectUnits(polyglotRepo(t), "shop")
	byName := map[string]buildUnit{}
	var names []string
	for _, u := range units {
		byName[u.Name] = u
		names = append(names, u.Name)
	}
	if want := []string{"api", "ios", "supabase", "web"}; !slices.Equal(names, want) {
		t.Fatalf("units = %v, want %v", names, want)
	}
	if api := byName["api"]; api.Dockerfile != "api/Dockerfile" || api.Port != 8080 || api.Kind != "service" {
		t.Errorf("api = %+v, want the Dockerfile unit on 8080", api)
	}
	for name, marker := range map[string]string{"ios": "ios/Package.swift", "supabase": "supabase/config.toml", "web": "web/package.json"} {
		if u := byName[name]; u.Marker != marker || u.Dockerfile != "" || len(u.Hooks) == 0 || u.Build == "" {
			t.Errorf("%s = %+v, want a non-Docker unit from %s with a hook example", name, u, marker)
		}
	}

	// A root package.json declaring workspaces is a monorepo root, not a
	// unit; a root Dockerfile is the project's own unit.
	mono := writeAppTree(t, map[string]string{
		"package.json":          `{"name":"mono","private":true,"workspaces":["apps/*"]}`,
		"apps/web/package.json": `{"name":"web"}`,
		"worker/Dockerfile":     "FROM scratch\nCMD [\"/worker\"]\n",
	})
	units, skipped := detectUnits(mono, "mono")
	if len(units) != 1 || units[0].Name != "worker" || units[0].Kind != "worker" {
		t.Errorf("monorepo units = %+v, want the worker alone", units)
	}
	if len(skipped) != 2 || !strings.Contains(skipped[0], "workspaces") || !strings.Contains(skipped[1], "apps/web/ is a library") {
		t.Errorf("skipped = %v, want the workspaces root and the library member apps/web named", skipped)
	}
	root, _ := detectUnits(writeAppTree(t, map[string]string{"Dockerfile": "FROM scratch\nEXPOSE 3000\n"}), "shop")
	if len(root) != 1 || root[0].Name != "shop" || root[0].Dir != "" || root[0].Dockerfile != "Dockerfile" {
		t.Errorf("root unit = %+v, want the project's own, from ./Dockerfile", root)
	}
}

// --kind any writes forge.yaml and deploy/kcl, never Go; refuses a repo with
// no unit (pointing at --kind observe) and a directory it is not run in;
// and a dry run writes nothing.
func TestNewAny_WritesDeclarationsNotGo(t *testing.T) {
	root := polyglotRepo(t)
	before := treeFiles(t, root)
	if err := runNewAny(newAnyInput{projectPath: root, projectName: "shop", envs: []string{"prod"}}); err == nil || !strings.Contains(err.Error(), "--in-place") {
		t.Fatalf("without --in-place: %v, want a refusal", err)
	}
	if err := runNewAny(newAnyInput{projectPath: root, projectName: "shop", inPlace: true, dryRun: true, envs: []string{"prod"}}); err != nil {
		t.Fatal(err)
	}
	if after := treeFiles(t, root); !slices.Equal(before, after) {
		t.Fatalf("a refusal or dry run wrote files: %v", after)
	}
	empty := writeAppTree(t, map[string]string{"README.md": "# nothing to build\n"})
	if err := runNewAny(newAnyInput{projectPath: empty, projectName: "shop", inPlace: true, envs: []string{"prod"}}); err == nil || !strings.Contains(err.Error(), "--kind observe") {
		t.Fatalf("no unit: %v, want a refusal pointing at --kind observe", err)
	}

	if err := runProjectNew(t, root, "--in-place", "--kind", "any", "--name", "shop", "--envs", "staging,prod"); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"forge.yaml", "deploy/kcl/kcl.mod", "deploy/kcl/kcl.mod.lock", "deploy/kcl/workloads.k", "deploy/kcl/staging/main.k", "deploy/kcl/prod/main.k"} {
		if !fileExists(filepath.Join(root, filepath.FromSlash(f))) {
			t.Errorf("--kind any did not write %s", f)
		}
	}
	for _, f := range []string{"go.mod", "cmd", "internal", "Taskfile.yml", "deploy/kcl/dev", "AGENTS.md"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(f))); err == nil {
			t.Errorf("--kind any wrote %s", f)
		}
	}
	wk, _ := os.ReadFile(filepath.Join(root, "deploy", "kcl", "workloads.k"))
	for _, want := range []string{`build = forge.DockerBuild {dockerfile = "api/Dockerfile", context = "api"}`, "forge does not build it", "fastlane beta", "supabase functions deploy"} {
		if !strings.Contains(string(wk), want) {
			t.Errorf("workloads.k lacks %q:\n%s", want, wk)
		}
	}
	prod, _ := os.ReadFile(filepath.Join(root, "deploy", "kcl", "prod", "main.k"))
	if n := strings.Count(string(prod), "| {runtime = forge.OnExternal {}}"); n != 4 {
		t.Errorf("prod binds %d workloads record-only, want 4:\n%s", n, prod)
	}
}

func TestNewUnits_NameCollisions(t *testing.T) {
	for _, kind := range []string{"any", "observe"} {
		t.Run(kind, func(t *testing.T) {
			root := writeAppTree(t, map[string]string{
				"foo/package.json":           `{}`,
				"foo-2/package.json":         `{}`,
				"foo_/package.json":          `{}`,
				"foo__/package.json":         `{}`,
				"migrate/package.json":       `{}`,
				"migrate-app/package.json":   `{}`,
				"migrate-app-2/package.json": `{}`,
			})
			units, _ := detectUnits(root, "shop")
			want := []string{"foo", "foo-2", "foo-3", "foo-4", "migrate", "migrate-app-3", "migrate-app-2"}
			var names []string
			idents := map[string]bool{}
			for _, u := range units {
				names = append(names, u.Name)
				id := workloadIdent(u.Name)
				if idents[id] {
					t.Errorf("duplicate KCL identifier %q", id)
				}
				idents[id] = true
			}
			if !slices.Equal(names, want) {
				t.Fatalf("names = %v, want %v", names, want)
			}
			if err := runProjectNew(t, root, "--in-place", "--kind", kind, "--name", "shop", "--envs", "prod"); err != nil {
				t.Fatal(err)
			}
			file := "deploy/envs/prod.yaml"
			if kind == "any" {
				file = "deploy/kcl/workloads.k"
			}
			raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range want {
				needle := `- name: "` + name + `"`
				if kind == "any" {
					needle = "\n" + workloadIdent(name) + " = fw.Workload {\n    name = \"" + name + "\"\n"
				}
				if n := strings.Count(string(raw), needle); n != 1 {
					t.Errorf("%s contains %q %d times, want once", file, needle, n)
				}
			}
		})
	}
}

func TestAnyNextStepsArePasteable(t *testing.T) {
	root := polyglotRepo(t)
	det := detectAny(root, "shop", []string{"staging", "prod"})
	lines := anyNextSteps(root, det, kindWriteCommand(projectKindAny, "shop", root, "", []string{"staging", "prod"}, false, false))
	want := map[string]bool{"project new": false, "env render": false, "login": false, "release record": false, "obs tokens create": false, "obs check": false, "skill load": false}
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
			t.Errorf("any next steps never name `%s`:\n%s", cmd, strings.Join(lines, "\n"))
		}
	}
}

// The polyglot repo, end to end: every env --kind any writes renders, every
// workload in it is bound to the external runtime (the Dockerfile'd one with
// its DockerBuild, the others with no build at all), and `forge release
// record` admits a record into it.
func TestNewAny_PolyglotRendersRecordOnly(t *testing.T) {
	testkit.Slow(t, "renders two envs through native KCL")
	root := polyglotRepo(t)
	if err := runNewAny(newAnyInput{projectPath: root, projectName: "shop", inPlace: true, envs: []string{"staging", "prod"}}); err != nil {
		t.Fatal(err)
	}
	for _, env := range []string{"staging", "prod"} {
		e, err := RenderKCL(t.Context(), root, env)
		if err != nil {
			t.Fatalf("render %s: %v", env, err)
		}
		if len(e.Workloads) != 4 || len(e.WorkloadsOn(RuntimeExternal)) != 4 {
			t.Fatalf("%s renders %d workloads, %d external; want 4 record-only", env, len(e.Workloads), len(e.WorkloadsOn(RuntimeExternal)))
		}
		if api := e.FindWorkload("api"); api == nil || api.Build.Type != "docker" {
			t.Errorf("%s api = %+v, want its DockerBuild", env, api)
		}
		for _, name := range []string{"ios", "supabase", "web"} {
			if w := e.FindWorkload(name); w == nil || (w.Build.Type != "" && w.Build.Type != "none") {
				t.Errorf("%s %s = %+v, want a workload forge builds nothing for", env, name, w)
			}
		}
		if _, err := admitDeclaredEnv(t.Context(), root, env); err != nil {
			t.Errorf("release record refuses %s: %v", env, err)
		}
	}
}

// An iOS app with a generated .xcodeproj (XcodeGen's project.yml at the
// root) beside Supabase Edge Functions kept in backend/functions: both are
// units, each bound with the preset for its tool. A project.yml that is not
// an XcodeGen spec, a nested Package.swift and a functions/ tree with no
// Deno entry point are not.
func TestDetectUnits_GeneratedXcodeProjectAndDenoFunctions(t *testing.T) {
	root := writeAppTree(t, map[string]string{
		"project.yml":                           "name: Acme\noptions:\n  deploymentTarget:\n    iOS: \"17.0\"\ntargets:\n  Acme:\n    type: application\n    platform: iOS\n    sources: [App]\n",
		"App/AcmeApp.swift":                     "import SwiftUI\n",
		"Packages/AcmeCore/Package.swift":       "// swift-tools-version:6.0\n",
		"backend/functions/get-config/index.ts": "import { json } from \"../_shared/http.ts\";\nDeno.serve(async (req) => json({}));\n",
		"backend/functions/_shared/http.ts":     "export const json = (b: unknown) => new Response(JSON.stringify(b));\n",
		"backend/migrations/001_init.sql":       "create table t (id int);\n",
		"ops/project.yml":                       "name: not-an-xcode-project\nowner: ops\n",
		"cloud/functions/hello/index.ts":        "export const hello = () => 'hi';\n",
	})
	units, _ := detectUnits(root, "acme")
	byName := map[string]buildUnit{}
	var names []string
	for _, u := range units {
		byName[u.Name] = u
		names = append(names, u.Name)
	}
	if want := []string{"acme", "backend"}; !slices.Equal(names, want) {
		t.Fatalf("units = %v, want %v", names, want)
	}
	if app := byName["acme"]; app.Marker != "project.yml" || app.Kind != "tool" || !strings.Contains(app.What, "XcodeGen") || !strings.Contains(app.Preset, "testflight.Upload") {
		t.Errorf("app unit = %+v, want the XcodeGen spec with the TestFlight preset", app)
	}
	if fns := byName["backend"]; fns.Marker != "backend/functions/get-config/index.ts" || !strings.Contains(fns.Preset, "supabase.Functions") {
		t.Errorf("functions unit = %+v, want the Deno functions layout with the Supabase preset", fns)
	}

	files, err := generatorRenderAny(t, detectAny(root, "acme", []string{"prod"}))
	if err != nil {
		t.Fatal(err)
	}
	mainK := files["deploy/kcl/prod/main.k"]
	for _, want := range []string{"runtime = supabase.Functions {", "runtime = testflight.Upload {", `"supabase", "functions", "deploy", "--yes"`} {
		if !strings.Contains(mainK, want) {
			t.Errorf("prod/main.k lacks %q:\n%s", want, mainK)
		}
	}
	if !strings.Contains(unitMarkerNames(), "project.yml") || !strings.Contains(unitMarkerNames(), "functions/<name>/index.ts") {
		t.Errorf("the no-unit refusal does not name the new markers: %s", unitMarkerNames())
	}
}

// generatorRenderAny renders det's files, keyed by path.
func generatorRenderAny(t *testing.T, det anyDetection) (map[string]string, error) {
	t.Helper()
	files, err := generator.RenderAnyScaffold(det.spec, "")
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, f := range files {
		out[f.Path] = string(f.Content)
	}
	return out, nil
}

// An env --kind observe (or obs init) already declared in deploy/envs is
// not declared again in KCL: both together render nowhere ("env declared
// twice"), so --kind any refuses, dry run included, and writes nothing.
func TestNewAny_RefusesAnEnvAnEnvDocumentDeclares(t *testing.T) {
	root := polyglotRepo(t)
	if err := runProjectNew(t, root, "--in-place", "--kind", "observe", "--name", "shop", "--envs", "prod"); err != nil {
		t.Fatal(err)
	}
	before := treeFiles(t, root)
	for _, dry := range []bool{true, false} {
		err := runNewAny(newAnyInput{projectPath: root, projectName: "shop", inPlace: true, dryRun: dry, envs: []string{"prod"}})
		if err == nil || !strings.Contains(err.Error(), "deploy/envs/prod.yaml") || !strings.Contains(err.Error(), "ONE place") {
			t.Fatalf("dry run %v: %v, want a refusal naming deploy/envs/prod.yaml", dry, err)
		}
	}
	if after := treeFiles(t, root); !slices.Equal(before, after) {
		t.Fatalf("the refusal wrote files: %v", after)
	}
	// Another env is still declared.
	if err := runNewAny(newAnyInput{projectPath: root, projectName: "shop", inPlace: true, envs: []string{"staging"}}); err != nil {
		t.Fatalf("staging: %v", err)
	}
}
