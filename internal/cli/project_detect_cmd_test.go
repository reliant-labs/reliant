package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/stackdetect"
)

// frameworkRepo is a repo whose units used to read as "a Node.js app" each:
// a Next.js static export, an Astro site and a Vite app, plus a Django API.
func frameworkRepo(t *testing.T) string {
	t.Helper()
	return writeAppTree(t, map[string]string{
		"landing/package.json":     `{"name":"landing","scripts":{"build":"next build"},"dependencies":{"next":"^15"}}`,
		"landing/next.config.mjs":  "export default { output: 'export' };\n",
		"blog/package.json":        `{"name":"blog","scripts":{"build":"astro build"},"dependencies":{"astro":"^5"}}`,
		"blog/astro.config.mjs":    "export default {};\n",
		"app/package.json":         `{"name":"app","scripts":{"build":"vite build"},"devDependencies":{"vite":"^6"}}`,
		"api/manage.py":            "import django\n",
		"api/requirements.txt":     "django\n",
		"api/Procfile":             "web: gunicorn api.wsgi --bind 0.0.0.0:8000\n",
		"supabase/config.toml":     "project_id = \"x\"\n",
		"docs/README.md":           "# docs\n",
		"node_modules/x/index.js":  "",
		".github/workflows/ci.yml": "on: push\n",
	})
}

// The detection names the framework, build and runtime where it used to say
// "a Node.js app" for every package.json.
func TestDetectUnits_NamesTheFramework(t *testing.T) {
	units, _ := detectUnits(frameworkRepo(t), "shop")
	by := map[string]buildUnit{}
	for _, u := range units {
		by[u.Name] = u
	}
	for name, want := range map[string]string{"landing": "nextjs-static", "blog": "astro", "app": "vite", "api": "django", "supabase": "supabase"} {
		u, ok := by[name]
		if !ok || u.Detected.Stack.ID != want {
			t.Errorf("%s = %+v, want stack %s", name, u.Detected.Stack, want)
		}
		if strings.Contains(u.What, "Node.js app") {
			t.Errorf("%s is still described as %q", name, u.What)
		}
	}
	if u := by["landing"]; u.Detected.Build.Kind != stackdetect.BuildFrontend || !u.Detected.Runtime.Hosted || u.Kind != "service" {
		t.Errorf("landing = %+v, want a hosted frontend build, still a record-only service workload", u)
	}
	if !strings.Contains(unitSummary(by["blog"]), "Astro") || !strings.Contains(unitSummary(by["blog"]), "dist/") {
		t.Errorf("summary = %q, want it to name Astro and its output", unitSummary(by["blog"]))
	}
}

// --kind any keeps its record-only semantics for a framework unit: a
// workload with no build, bound OnExternal, whose `# check:` notes name the
// framework, build and runtime.
func TestNewAny_FrameworkUnitsStayRecordOnly(t *testing.T) {
	root := frameworkRepo(t)
	if err := runNewAny(newAnyInput{projectPath: root, projectName: "shop", inPlace: true, envs: []string{"prod"}}); err != nil {
		t.Fatal(err)
	}
	wk, _ := os.ReadFile(filepath.Join(root, "deploy", "kcl", "workloads.k"))
	for _, want := range []string{"Next.js (static export)", "Astro", "Vite", "Django", "npm run build → out/", "hosted by Reliant Cloud with no further config", "not hosted zero-config"} {
		if !strings.Contains(string(wk), want) {
			t.Errorf("workloads.k lacks %q:\n%s", want, wk)
		}
	}
	if strings.Contains(string(wk), "forge.DockerBuild") {
		t.Errorf("a unit with no Dockerfile got a DockerBuild:\n%s", wk)
	}
	prod, _ := os.ReadFile(filepath.Join(root, "deploy", "kcl", "prod", "main.k"))
	if n := strings.Count(string(prod), "| {runtime = forge.OnExternal {}}"); n != 5 {
		t.Errorf("prod binds %d workloads record-only, want 5:\n%s", n, prod)
	}
}

func runDetect(t *testing.T, args ...string) string {
	t.Helper()
	var out strings.Builder
	cmd := newProjectDetectCmd()
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestProjectDetect_JSON(t *testing.T) {
	root := frameworkRepo(t)
	before := treeFiles(t, root)
	var rep stackdetect.Report
	raw := runDetect(t, root, "--json")
	if err := json.Unmarshal([]byte(raw), &rep); err != nil {
		t.Fatalf("%v\n%s", err, raw)
	}
	if rep.Schema != "forge.detect/v1" || rep.Root != root {
		t.Errorf("schema %q root %q", rep.Schema, rep.Root)
	}
	var ids []string
	for _, u := range rep.Units {
		ids = append(ids, u.Dir+":"+u.Stack.ID)
	}
	if got, want := strings.Join(ids, " "), "api:django app:vite blog:astro landing:nextjs-static supabase:supabase"; got != want {
		t.Errorf("units = %s, want %s", got, want)
	}
	if !slicesEqualTree(before, treeFiles(t, root)) {
		t.Errorf("detect is read-only, but the tree changed")
	}
}

func TestProjectDetect_TextAndNoUnit(t *testing.T) {
	out := runDetect(t, frameworkRepo(t))
	for _, want := range []string{"landing/ — Next.js (static export) (nextjs-static)", "forge.Frontend {type = \"nextjs\", public_dir = \"out\"}", "hosted by Reliant Cloud with no further config", "blog/ — Astro", "not hosted zero-config", "(the Procfile's web process)"} {
		if !strings.Contains(out, want) {
			t.Errorf("text output lacks %q:\n%s", want, out)
		}
	}
	empty := runDetect(t, writeAppTree(t, map[string]string{"README.md": "x\n"}))
	if !strings.Contains(empty, "No build unit forge recognizes") {
		t.Errorf("empty repo output = %q", empty)
	}
	var rep stackdetect.Report
	if err := json.Unmarshal([]byte(runDetect(t, writeAppTree(t, map[string]string{"README.md": "x\n"}), "--json")), &rep); err != nil || rep.Units == nil {
		t.Errorf("an empty repo's units must encode as [], got %+v (%v)", rep, err)
	}
	cmd := newProjectDetectCmd()
	cmd.SetArgs([]string{filepath.Join(t.TempDir(), "missing")})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Errorf("a missing directory: %v, want a refusal", err)
	}
}

func slicesEqualTree(a, b []string) bool { return strings.Join(a, "\n") == strings.Join(b, "\n") }
