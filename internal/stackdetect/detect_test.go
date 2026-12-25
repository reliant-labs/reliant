package stackdetect

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// want is what one fixture's single unit must say. Zero fields are asserted
// as zero, so a guess that turns into a detection (or the reverse) fails.
type want struct {
	id, language, framework string
	marker                  string
	build                   Build
	runtime                 Runtime
}

func fixture(name string) string { return filepath.Join("testdata", name) }

func TestDetect_Fixtures(t *testing.T) {
	cases := map[string]want{
		"nextjs-static": {
			id: "nextjs-static", language: "typescript", framework: "Next.js (static export)", marker: "package.json",
			build:   Build{Kind: BuildFrontend, Command: "npm run build", Output: "out", FrontendType: "nextjs", AssetDir: "_next/static", PackageManager: "npm"},
			runtime: Runtime{Kind: RuntimeStatic, Hosted: true},
		},
		"nextjs-server": {
			id: "nextjs", language: "javascript", framework: "Next.js (server)", marker: "package.json",
			build:   Build{Kind: BuildTemplate, Context: ".", Template: "nextjs", Command: "npm run build", Output: ".next", PackageManager: "npm"},
			runtime: Runtime{Kind: RuntimeService, Port: 3100, PortSource: StartPackageScript, Start: "npm start", StartSource: StartPackageScript, Hosted: true},
		},
		"nextjs-no-config": {
			id: "nextjs", language: "javascript", framework: "Next.js (server)", marker: "package.json",
			build:   Build{Kind: BuildTemplate, Context: ".", Template: "nextjs", Command: "npm run build", Output: ".next", PackageManager: "npm"},
			runtime: Runtime{Kind: RuntimeService, Port: 3000, PortSource: PortGuess, Start: "npx next start", StartSource: StartGuess, Hosted: true},
		},
		"astro-static": {
			id: "astro", language: "javascript", framework: "Astro", marker: "package.json",
			build:   Build{Kind: BuildFrontend, FrontendType: "static", Command: "npm run build", Output: "dist", PackageManager: "npm"},
			runtime: Runtime{Kind: RuntimeStatic, Hosted: true},
		},
		"astro-node": {
			id: "astro", language: "javascript", framework: "Astro", marker: "package.json",
			build:   Build{Kind: BuildTemplate, Context: ".", Template: "astro", Command: "npm run build", Output: "dist", PackageManager: "npm"},
			runtime: Runtime{Kind: RuntimeService, Port: 4321, PortSource: PortGuess, Start: "npm start", StartSource: StartPackageScript, Hosted: true},
		},
		"vite-react": {
			id: "vite", language: "typescript", framework: "Vite", marker: "package.json",
			build:   Build{Kind: BuildFrontend, Command: "npm run build", Output: "dist", FrontendType: "vite", AssetDir: "assets", PackageManager: "pnpm"},
			runtime: Runtime{Kind: RuntimeStatic, Hosted: true},
		},
		"vite-outdir": {
			id: "vite", language: "javascript", framework: "Vite", marker: "package.json",
			build:   Build{Kind: BuildFrontend, Command: "npm run build", Output: "build", FrontendType: "vite", AssetDir: "assets", PackageManager: "npm"},
			runtime: Runtime{Kind: RuntimeStatic, Hosted: true},
		},
		"sveltekit-static": {
			id: "sveltekit", language: "javascript", framework: "SvelteKit", marker: "package.json",
			build:   Build{Kind: BuildFrontend, FrontendType: "static", Command: "npm run build", Output: "build", PackageManager: "npm"},
			runtime: Runtime{Kind: RuntimeStatic, Hosted: true},
		},
		"sveltekit-node": {
			id: "sveltekit", language: "javascript", framework: "SvelteKit", marker: "package.json",
			build:   Build{Kind: BuildTemplate, Context: ".", Template: "sveltekit", Command: "npm run build", Output: "build", PackageManager: "npm"},
			runtime: Runtime{Kind: RuntimeService, Port: 3000, PortSource: PortGuess, Start: "node build", StartSource: StartGuess, Hosted: true},
		},
		"sveltekit-auto": {
			id: "sveltekit", language: "javascript", framework: "SvelteKit", marker: "package.json",
			build:   Build{Kind: BuildShell, Command: "npm run build", Output: ".svelte-kit", PackageManager: "npm"},
			runtime: Runtime{Kind: RuntimeService},
		},
		"remix": {
			id: "remix", language: "javascript", framework: "Remix", marker: "package.json",
			build:   Build{Kind: BuildTemplate, Context: ".", Template: "remix", Command: "npm run build", Output: "build", PackageManager: "npm"},
			runtime: Runtime{Kind: RuntimeService, Port: 3000, PortSource: PortGuess, Start: "npm start", StartSource: StartPackageScript, Hosted: true},
		},
		"nuxt-generate": {
			id: "nuxt", language: "javascript", framework: "Nuxt", marker: "package.json",
			build:   Build{Kind: BuildFrontend, FrontendType: "static", Command: "npm run build", Output: ".output/public", PackageManager: "npm"},
			runtime: Runtime{Kind: RuntimeStatic, Hosted: true},
		},
		"nuxt-server": {
			id: "nuxt", language: "javascript", framework: "Nuxt", marker: "package.json",
			build:   Build{Kind: BuildTemplate, Context: ".", Template: "nuxt", Command: "npm run build", Output: ".output", PackageManager: "npm"},
			runtime: Runtime{Kind: RuntimeService, Port: 3000, PortSource: PortGuess, Start: "node .output/server/index.mjs", StartSource: StartGuess, Hosted: true},
		},
		"html": {
			id: "html", language: "html", framework: "Plain HTML", marker: "index.html",
			build:   Build{Kind: BuildFrontend, FrontendType: "static", Output: "."},
			runtime: Runtime{Kind: RuntimeStatic, Hosted: true},
		},
		"hugo": {
			id: "hugo", language: "go", framework: "Hugo", marker: "hugo.toml",
			build:   Build{Kind: BuildFrontend, FrontendType: "static", Command: "hugo --minify", Output: "public"},
			runtime: Runtime{Kind: RuntimeStatic, Hosted: true},
		},
		"hugo-with-postcss": {
			id: "hugo", language: "go", framework: "Hugo", marker: "config.toml",
			build:   Build{Kind: BuildFrontend, FrontendType: "static", Command: "hugo --minify", Output: "_out"},
			runtime: Runtime{Kind: RuntimeStatic, Hosted: true},
		},
		"eleventy": {
			id: "eleventy", language: "javascript", framework: "Eleventy", marker: "package.json",
			build:   Build{Kind: BuildFrontend, FrontendType: "static", Command: "npm run build", Output: "dist", PackageManager: "npm"},
			runtime: Runtime{Kind: RuntimeStatic, Hosted: true},
		},
		"node-express": {
			id: "node", language: "javascript", framework: "Express", marker: "package.json",
			build:   Build{Kind: BuildTemplate, Context: ".", Template: "node", PackageManager: "npm"},
			runtime: Runtime{Kind: RuntimeService, Port: 4000, PortSource: StartPackageScript, Start: "npm start", StartSource: StartPackageScript, Hosted: true},
		},
		"node-nest": {
			id: "node", language: "typescript", framework: "NestJS", marker: "package.json",
			build:   Build{Kind: BuildTemplate, Context: ".", Template: "node", Command: "npm run build", PackageManager: "npm"},
			runtime: Runtime{Kind: RuntimeService, Port: 3000, PortSource: PortGuess, Start: "npm start", StartSource: StartPackageScript, Hosted: true},
		},
		"node-script": {
			id: "node", language: "javascript", framework: "Node.js", marker: "package.json",
			build:   Build{Kind: BuildShell, Command: "npm run build", PackageManager: "npm"},
			runtime: Runtime{Kind: RuntimeService},
		},
		"django": {
			id: "django", language: "python", framework: "Django", marker: "manage.py",
			build:   Build{Kind: BuildTemplate, Context: ".", Template: "django"},
			runtime: Runtime{Kind: RuntimeService, Port: 8080, PortSource: StartProcfile, Start: "gunicorn shop.wsgi --bind 0.0.0.0:8080", StartSource: StartProcfile, Hosted: true},
		},
		"fastapi": {
			id: "fastapi", language: "python", framework: "FastAPI", marker: "pyproject.toml",
			build:   Build{Kind: BuildTemplate, Context: ".", Template: "fastapi"},
			runtime: Runtime{Kind: RuntimeService, Port: 8000, PortSource: PortGuess, Start: "uvicorn main:app --host 0.0.0.0 --port 8000", StartSource: StartGuess, Hosted: true},
		},
		"flask": {
			id: "flask", language: "python", framework: "Flask", marker: "requirements.txt",
			build:   Build{Kind: BuildTemplate, Context: ".", Template: "flask"},
			runtime: Runtime{Kind: RuntimeService, Port: 5000, PortSource: PortGuess, Start: "flask run --host 0.0.0.0 --port 5000", StartSource: StartGuess, Hosted: true},
		},
		"python-generic": {
			id: "python", language: "python", framework: "Python", marker: "requirements.txt",
			build:   Build{Kind: BuildNone},
			runtime: Runtime{Kind: RuntimeService},
		},
		"rails": {
			id: "rails", language: "ruby", framework: "Ruby on Rails", marker: "Gemfile",
			build:   Build{Kind: BuildTemplate, Context: ".", Template: "rails"},
			runtime: Runtime{Kind: RuntimeService, Port: 3000, PortSource: PortGuess, Start: "bin/rails server -b 0.0.0.0 -p 3000", StartSource: StartGuess, Hosted: true},
		},
		"ruby-rack": {
			id: "ruby", language: "ruby", framework: "Rack", marker: "Gemfile",
			build:   Build{Kind: BuildTemplate, Context: ".", Template: "ruby"},
			runtime: Runtime{Kind: RuntimeService, Port: 9292, PortSource: PortGuess, Start: "bundle exec rackup -o 0.0.0.0 -p 9292", StartSource: StartGuess, Hosted: true},
		},
		"go": {
			id: "go", language: "go", framework: "Go", marker: "go.mod",
			build:   Build{Kind: BuildTemplate, Context: ".", Template: "go", Command: "go build ./..."},
			runtime: Runtime{Kind: RuntimeService, Port: 8080, PortSource: PortGuess, Hosted: true},
		},
		"go-library": {
			id: "go", language: "go", framework: "Go", marker: "go.mod",
			build:   Build{Kind: BuildShell, Command: "go build ./..."},
			runtime: Runtime{Kind: RuntimeService},
		},
		"rust": {
			id: "rust", language: "rust", framework: "Rust (Axum)", marker: "Cargo.toml",
			build:   Build{Kind: BuildTemplate, Context: ".", Template: "rust", Command: "cargo build --release", Output: "target/release"},
			runtime: Runtime{Kind: RuntimeService, Port: 8080, PortSource: PortGuess, Start: "./target/release/svc", StartSource: StartCargoBin, Hosted: true},
		},
		"docker": {
			id: "docker", language: "javascript", framework: "Docker", marker: "Dockerfile",
			build:   Build{Kind: BuildDocker, Dockerfile: "Dockerfile", Context: "."},
			runtime: Runtime{Kind: RuntimeService, Port: 8080, PortSource: PortDockerfileExpose, Start: "node index.js", StartSource: StartDockerfileCmd, Hosted: true},
		},
	}
	for name, w := range cases {
		t.Run(name, func(t *testing.T) {
			units, skipped := Detect(fixture(name))
			if len(units) != 1 {
				t.Fatalf("units = %d (%+v), skipped %v; want exactly one", len(units), units, skipped)
			}
			u := units[0]
			if u.Dir != "." || u.Marker != w.marker {
				t.Errorf("dir %q marker %q, want . and %q", u.Dir, u.Marker, w.marker)
			}
			if u.Stack != (Stack{ID: w.id, Language: w.language, Framework: w.framework}) {
				t.Errorf("stack = %+v, want %s / %s / %s", u.Stack, w.id, w.language, w.framework)
			}
			if u.Build != w.build {
				t.Errorf("build = %+v\nwant    %+v", u.Build, w.build)
			}
			// Note is prose: assert it exists exactly when the unit is not
			// hosted or says how to host it, not its words.
			got := u.Runtime
			note := got.Note
			got.Note = ""
			if got != w.runtime {
				t.Errorf("runtime = %+v\nwant      %+v", got, w.runtime)
			}
			if !got.Hosted && note == "" && w.id != "docker" {
				t.Errorf("a unit that is not hosted must say what is missing: %+v", u.Runtime)
			}
			if u.What == "" || u.Runtime.Summary() == "" {
				t.Errorf("no description: %+v", u)
			}
		})
	}
}

// Nothing is hosted that a test does not prove: a Dockerfile, a Next.js
// static export or a Vite app (forge's own static build), a static-site stack
// in hostedStatic (internal/deploytarget's slow lane builds its fixture), or a
// maintained Dockerfile in hostedTemplates (internal/stackdocker's slow lane
// builds and serves it). A workspace member is held to its workspace's proof.
func TestDetect_OnlyProvenHostingIsClaimed(t *testing.T) {
	entries, err := os.ReadDir("testdata")
	if err != nil || len(entries) == 0 {
		t.Fatalf("no fixtures under testdata: %v", err)
	}
	for _, e := range entries {
		units, _ := Detect(fixture(e.Name()))
		for _, u := range units {
			if !u.Runtime.Hosted {
				if u.Runtime.Note == "" && u.Build.Kind != BuildDocker {
					t.Errorf("%s/%s: not hosted, and no note says what is missing", e.Name(), u.Dir)
				}
				continue
			}
			var proven bool
			switch u.Build.Kind {
			case BuildDocker:
				proven = true
			case BuildFrontend:
				proven = u.Build.FrontendType == "nextjs" || u.Build.FrontendType == "vite" ||
					(u.Build.FrontendType == StaticFrontendType && hostedStatic[staticStackID(u)])
			case BuildTemplate:
				proven = hostedTemplates[u.Build.Template] && u.Workspace == nil
			}
			if u.Workspace != nil && u.Build.Kind == BuildFrontend && !hostedWorkspaceFrontends[u.Workspace.Kind] {
				proven = false
			}
			if !proven {
				t.Errorf("%s/%s claims hosted without a proof: build %+v runtime %+v", e.Name(), u.Dir, u.Build, u.Runtime)
			}
		}
	}
}

// staticStackID is the hostedStatic id of a static unit.
func staticStackID(u Unit) string {
	if strings.Contains(u.What, "SPA mode") {
		return u.Stack.ID + "-spa"
	}
	return u.Stack.ID
}

// A port or start command read from nothing in the repo says it is a guess.
func TestDetect_GuessesAreLabelled(t *testing.T) {
	entries, err := os.ReadDir("testdata")
	if err != nil || len(entries) == 0 {
		t.Fatalf("no fixtures under testdata: %v", err)
	}
	for _, e := range entries {
		units, _ := Detect(fixture(e.Name()))
		for _, u := range units {
			r := u.Runtime
			if (r.Port > 0) != (r.PortSource != "") || (r.Start != "") != (r.StartSource != "") {
				t.Errorf("%s: port %d (%q) start %q (%q): a value without its source, or a source without a value", e.Name(), r.Port, r.PortSource, r.Start, r.StartSource)
			}
		}
	}
}

func TestDetect_Skips(t *testing.T) {
	t.Run("workspaces root", func(t *testing.T) {
		units, skipped := Detect(fixture("monorepo"))
		var dirs []string
		for _, u := range units {
			dirs = append(dirs, u.Dir+":"+u.Stack.ID)
		}
		if want := []string{"api:go", "docs:html", "apps/web:vite"}; !slices.Equal(dirs, want) {
			t.Errorf("units = %v, want %v (apps/web is the workspace's member; node_modules is no unit)", dirs, want)
		}
		if web := units[len(units)-1]; web.Workspace == nil || web.Workspace.Kind != WorkspaceNPM || !web.Runtime.Hosted {
			t.Errorf("apps/web = %+v / %+v, want an npm workspace member, hosted (npm members are proven)", web.Workspace, web.Runtime)
		}
		if len(skipped) != 1 || !strings.Contains(skipped[0], "workspaces") {
			t.Errorf("skipped = %v, want the workspaces root named", skipped)
		}
	})
	t.Run("cargo workspace root", func(t *testing.T) {
		units, skipped := Detect(fixture("rust-workspace"))
		if len(units) != 1 || units[0].Dir != "crates/api" || units[0].Workspace == nil || units[0].Workspace.Kind != WorkspaceCargo {
			t.Errorf("units %+v, want the member crates/api", units)
		}
		if len(units) == 1 && (units[0].Runtime.Hosted || units[0].Build.Template != "rust") {
			t.Errorf("a cargo member builds from forge's Rust Dockerfile but is never claimed hosted (its context lacks the workspace): %+v", units[0])
		}
		if len(skipped) != 1 || !strings.Contains(skipped[0], "[workspace]") {
			t.Errorf("skipped %v, want the workspace root passed over", skipped)
		}
	})
	t.Run("pnpm workspace with turborepo", func(t *testing.T) {
		units, skipped := Detect(fixture("monorepo-pnpm"))
		var dirs []string
		for _, u := range units {
			dirs = append(dirs, u.Dir+":"+u.Stack.ID)
			if u.Workspace == nil || u.Workspace.Kind != WorkspacePNPM || !slices.Equal(u.Workspace.Tools, []string{"turborepo"}) {
				t.Errorf("%s: workspace = %+v, want pnpm with turborepo", u.Dir, u.Workspace)
			}
		}
		if want := []string{"apps/api:node", "apps/site:astro"}; !slices.Equal(dirs, want) {
			t.Errorf("units = %v, want %v", dirs, want)
		}
		if !slices.ContainsFunc(skipped, func(s string) bool { return strings.HasPrefix(s, "packages/ui/") && strings.Contains(s, "library") }) {
			t.Errorf("skipped = %v, want packages/ui named as a library", skipped)
		}
	})
	t.Run("go.work", func(t *testing.T) {
		units, skipped := Detect(fixture("go-work"))
		if len(units) != 1 || units[0].Dir != "services/api" || units[0].Workspace == nil || units[0].Workspace.Kind != WorkspaceGo {
			t.Errorf("units = %+v, want the go.work member services/api", units)
		}
		if !slices.ContainsFunc(skipped, func(s string) bool { return strings.HasPrefix(s, "libs/util/") }) {
			t.Errorf("skipped = %v, want libs/util named as a library", skipped)
		}
	})
	t.Run("one unit per top-level directory", func(t *testing.T) {
		units, _ := Detect(fixture("docker-worker"))
		if len(units) != 2 || units[0].Dir != "queue" || units[0].Runtime.Kind != RuntimeWorker || units[1].Dir != "web" || units[1].Runtime.Port != 8000 {
			t.Errorf("units = %+v, want queue (worker) then web (:8000)", units)
		}
	})
	t.Run("go library says so", func(t *testing.T) {
		units, _ := Detect(fixture("go-library"))
		if len(units) != 1 || len(units[0].Notes) == 0 {
			t.Errorf("a Go module with no main package should say it may be a library: %+v", units)
		}
	})
}

// A Dockerfile wins over every framework marker beside it, and Rails and
// Django (which carry a package.json for assets) win over Node.
func TestDetect_Precedence(t *testing.T) {
	if u, _ := Detect(fixture("docker")); u[0].Stack.ID != "docker" {
		t.Errorf("a Dockerfile beside a Next.js static export = %s, want docker", u[0].Stack.ID)
	}
	if u, _ := Detect(fixture("rails")); u[0].Stack.ID != "rails" {
		t.Errorf("Rails with a package.json = %s, want rails", u[0].Stack.ID)
	}
	if u, _ := Detect(fixture("hugo-with-postcss")); u[0].Stack.ID != "hugo" {
		t.Errorf("Hugo with a package.json for postcss = %s, want hugo", u[0].Stack.ID)
	}
}

// The document is versioned and stable: a repo with no unit still encodes
// arrays, never null.
func TestReport_JSONShape(t *testing.T) {
	units, skipped := Detect(fixture("vite-react"))
	raw, err := json.Marshal(NewReport("/repo", units, skipped))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["schema"] != "forge.detect/v1" || doc["root"] != "/repo" {
		t.Errorf("document = %s", raw)
	}
	unit := doc["units"].([]any)[0].(map[string]any)
	for _, k := range []string{"dir", "marker", "what", "stack", "build", "runtime", "external"} {
		if _, ok := unit[k]; !ok {
			t.Errorf("unit lacks %q: %v", k, unit)
		}
	}
	hosted, ok := unit["runtime"].(map[string]any)["hosted"]
	if !ok || hosted != true {
		t.Errorf("runtime.hosted must always be present and true for a Vite app: %v", unit["runtime"])
	}
	empty, _ := json.Marshal(NewReport("/x", nil, nil))
	if !strings.Contains(string(empty), `"units":[]`) || !strings.Contains(string(empty), `"skipped":[]`) {
		t.Errorf("an empty report = %s, want [] for both lists", empty)
	}
}
