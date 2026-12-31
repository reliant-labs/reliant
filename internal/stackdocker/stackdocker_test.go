package stackdocker

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/stackdetect"
)

var (
	fromRE     = regexp.MustCompile(`(?m)^FROM\s+(?:--platform=\S+\s+)?(\S+)(?:\s+AS\s+\S+)?\s*$`)
	userRE     = regexp.MustCompile(`(?m)^USER\s+(\S+)\s*$`)
	exposeRE   = regexp.MustCompile(`(?m)^EXPOSE\s+(\d+)\s*$`)
	cmdExecRE  = regexp.MustCompile(`(?m)^CMD \[`)
	versionTag = regexp.MustCompile(`:\d+(\.\d+)*`)
)

// templateUnits detects root and returns its units that build from a template.
func templateUnits(t *testing.T, root string) []stackdetect.Unit {
	t.Helper()
	units, _ := stackdetect.Detect(root)
	var out []stackdetect.Unit
	for _, u := range units {
		if u.Build.Kind == stackdetect.BuildTemplate {
			out = append(out, u)
		}
	}
	return out
}

// writeTree makes files under a fresh root and returns its one template unit.
func writeTree(t *testing.T, files map[string]string) (string, stackdetect.Unit) {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	units := templateUnits(t, root)
	if len(units) != 1 {
		t.Fatalf("detected %d template units, want 1: %+v", len(units), units)
	}
	return root, units[0]
}

// checkSound asserts the instruction-level rules every forge Dockerfile keeps.
func checkSound(t *testing.T, r Rendered) {
	t.Helper()
	df := string(r.Dockerfile)
	if !strings.HasPrefix(df, "# syntax=docker/dockerfile:1\n") {
		t.Errorf("Dockerfile does not start with the syntax directive:\n%s", df)
	}
	froms := fromRE.FindAllStringSubmatch(df, -1)
	if len(froms) == 0 {
		t.Fatalf("no FROM:\n%s", df)
	}
	for _, f := range froms {
		img := f[1]
		if strings.HasSuffix(img, ":latest") || !strings.Contains(img, ":") {
			t.Errorf("FROM %s is not pinned to a tag", img)
		}
		if !versionTag.MatchString(img) && img != "debian:bookworm-slim" {
			t.Errorf("FROM %s pins no version line", img)
		}
	}
	runtime := df[strings.LastIndex(df, "\nFROM ")+1:]
	users := userRE.FindAllStringSubmatch(runtime, -1)
	if len(users) == 0 {
		t.Fatalf("the runtime stage has no USER: the image runs as root:\n%s", runtime)
	}
	if last := users[len(users)-1][1]; last == "root" || last == "0" {
		t.Errorf("the runtime USER is %s", last)
	}
	ex := exposeRE.FindAllStringSubmatch(df, -1)
	if len(ex) != 1 || ex[0][1] != strconv.Itoa(r.Port) {
		t.Errorf("EXPOSE = %v, want exactly %d", ex, r.Port)
	}
	if !strings.Contains(runtime, "PORT="+strconv.Itoa(r.Port)) {
		t.Errorf("the runtime stage does not set PORT=%d:\n%s", r.Port, runtime)
	}
	if !cmdExecRE.MatchString(df) {
		t.Errorf("no exec-form CMD:\n%s", df)
	}
	if strings.Contains(df, "<no value>") || strings.Contains(df, "{{") {
		t.Errorf("unrendered template action:\n%s", df)
	}
	if !strings.HasSuffix(df, "\n") || strings.HasSuffix(df, "\n\n") {
		t.Errorf("Dockerfile must end with exactly one newline")
	}
	ign := string(r.Dockerignore)
	for _, want := range []string{".git\n", ".forge\n", ".env\n", ".env.*\n", "deploy/\n", "secrets/\n"} {
		if !strings.Contains(ign, want) {
			t.Errorf(".dockerignore lacks %q:\n%s", strings.TrimSpace(want), ign)
		}
	}
}

func TestTemplatesMatchDetector(t *testing.T) {
	if !slices.Equal(Templates(), stackdetect.DockerTemplates()) {
		t.Fatalf("Templates() = %v, want stackdetect.DockerTemplates() = %v", Templates(), stackdetect.DockerTemplates())
	}
	for _, id := range Templates() {
		if _, ok := builders[id]; !ok {
			t.Errorf("template %q has no builder", id)
		}
		if tmpl.Lookup(id+".Dockerfile.tmpl") == nil {
			t.Errorf("template %q has no templates/%s.Dockerfile.tmpl", id, id)
		}
	}
	for id := range builders {
		if !slices.Contains(Templates(), id) {
			t.Errorf("builder %q is not a detector template", id)
		}
	}
}

// TestHostedTemplatesHaveFixtures: a stack is claimed hosted only with a
// fixture the slow lane builds and serves.
func TestHostedTemplatesHaveFixtures(t *testing.T) {
	for _, id := range stackdetect.HostedTemplates() {
		if st, err := os.Stat(filepath.Join("testdata", id)); err != nil || !st.IsDir() {
			t.Errorf("hosted template %q has no fixture directory testdata/%s", id, id)
		}
	}
}

// TestFixturesAreHosted is the other direction: a fixture the slow lane
// proves is claimed in stackdetect's hostedTemplates, so a passing stack is
// never left reported as unverified.
func TestFixturesAreHosted(t *testing.T) {
	hosted := stackdetect.HostedTemplates()
	dirs, err := filepath.Glob("testdata/*")
	if err != nil || len(dirs) == 0 {
		t.Fatalf("no fixtures under testdata: %v", err)
	}
	for _, d := range dirs {
		if id := filepath.Base(d); !slices.Contains(hosted, id) {
			t.Errorf("fixture testdata/%s is not in stackdetect hostedTemplates", id)
		}
	}
}

// TestEveryDetectedTemplateUnitRenders renders every template unit in
// stackdetect's fixtures and this package's, and checks each file is sound.
func TestEveryDetectedTemplateUnitRenders(t *testing.T) {
	var roots []string
	for _, glob := range []string{"testdata/*", "../stackdetect/testdata/*"} {
		m, _ := filepath.Glob(glob)
		roots = append(roots, m...)
	}
	rendered := map[string]bool{}
	for _, root := range roots {
		for _, u := range templateUnits(t, root) {
			t.Run(filepath.Base(root), func(t *testing.T) {
				r, err := Render(root, u)
				if err != nil {
					// The detector's own fixtures are deliberately thin (an
					// express app with no lockfile, a Rails app with no
					// config): a refusal must name what is missing.
					t.Logf("not renderable: %v", err)
					if strings.TrimSpace(err.Error()) == "" {
						t.Fatal("empty error")
					}
					return
				}
				rendered[r.Template] = true
				checkSound(t, r)
			})
		}
	}
	for _, id := range Templates() {
		if !rendered[id] {
			t.Errorf("no fixture renders template %q", id)
		}
	}
}

func TestRenderPythonProcfile(t *testing.T) {
	root, u := writeTree(t, map[string]string{
		"requirements.txt": "requests\ngunicorn\n",
		"Procfile":         "web: gunicorn app:app --bind 0.0.0.0:9000\n",
		"app.py":           "",
	})
	r, err := Render(root, u)
	if err != nil {
		t.Fatal(err)
	}
	df := string(r.Dockerfile)
	if r.Template != "python" || r.Port != 9000 || !strings.Contains(df, `"exec gunicorn app:app --bind 0.0.0.0:9000"`) {
		t.Errorf("template %q port %d:\n%s", r.Template, r.Port, df)
	}
	if strings.Contains(df, `pip install "gunicorn"`) {
		t.Errorf("gunicorn is declared and must not be installed again:\n%s", df)
	}
	checkSound(t, r)
}

func TestRenderPerStack(t *testing.T) {
	cases := []struct {
		fixture  string
		template string
		port     int
		contains []string
		absent   []string
		assume   []string
	}{
		{fixture: "node", template: "node", port: 3000,
			contains: []string{"FROM node:22-alpine AS build", "npm ci", "COPY package.json ./package.json", `CMD ["node", "server.js"]`, "USER node", "--mount=type=cache,target=/root/.npm"},
			absent:   []string{"npm prune"}},
		{fixture: "nextjs", template: "nextjs", port: 3000,
			contains: []string{"RUN npm run build", `CMD ["next", "start"]`, "NEXT_TELEMETRY_DISABLED=1", "HOSTNAME=0.0.0.0"}},
		{fixture: "fastapi", template: "fastapi", port: 8000,
			contains: []string{"pip install .", `uvicorn main:app --host 0.0.0.0 --port $PORT`, "python:3.12-slim"},
			assume:   []string{"uvicorn is not in the project's dependencies"}},
		{fixture: "flask", template: "flask", port: 5000,
			contains: []string{"pip install -r requirements.txt", "gunicorn app:app --bind 0.0.0.0:$PORT", "COPY requirements.txt ./"}},
		{fixture: "django", template: "django", port: 8000,
			contains: []string{"gunicorn shop.wsgi:application --bind 0.0.0.0:$PORT"}},
		{fixture: "go", template: "go", port: 8080,
			contains: []string{"FROM --platform=$BUILDPLATFORM golang:" + goOldestMinor + "-alpine", "GOOS=$TARGETOS GOARCH=$TARGETARCH", "CGO_ENABLED=0", "-o /out/server .", `CMD ["server"]`, "COPY go.mod go.sum* ./", "go mod download"},
			assume:   []string{"go.mod asks for Go 1.23, which the Go project no longer supports"}},
		{fixture: "rust", template: "rust", port: 8080,
			contains: []string{"FROM rust:1-slim-bookworm AS build", "FROM debian:bookworm-slim AS runtime", "cargo build --release --locked", "target/release/fixture", "COPY Cargo.toml Cargo.lock* ./"}},
	}
	for _, c := range cases {
		t.Run(c.fixture, func(t *testing.T) {
			root := filepath.Join("testdata", c.fixture)
			units := templateUnits(t, root)
			if len(units) != 1 {
				t.Fatalf("detected %d template units in %s, want 1", len(units), root)
			}
			r, err := Render(root, units[0])
			if err != nil {
				t.Fatal(err)
			}
			if r.Template != c.template || r.Port != c.port {
				t.Errorf("template %q port %d, want %q %d", r.Template, r.Port, c.template, c.port)
			}
			df := string(r.Dockerfile)
			for _, s := range c.contains {
				if !strings.Contains(df, s) {
					t.Errorf("Dockerfile lacks %q:\n%s", s, df)
				}
			}
			for _, s := range c.absent {
				if strings.Contains(df, s) {
					t.Errorf("Dockerfile has %q:\n%s", s, df)
				}
			}
			for _, a := range c.assume {
				if !slices.ContainsFunc(r.Assumptions, func(s string) bool { return strings.Contains(s, a) }) {
					t.Errorf("assumptions %q lack %q", r.Assumptions, a)
				}
			}
			checkSound(t, r)
		})
	}
}

// TestGoRuntimeTakesAlpinesPublishedFixes: the published base image trails its
// own package repository. The upgrade follows ARG FORGE_DATE, without which
// docker would answer a rebuild with the earlier build's layer.
func TestGoRuntimeTakesAlpinesPublishedFixes(t *testing.T) {
	root := filepath.Join("testdata", "go")
	r, err := Render(root, templateUnits(t, root)[0])
	if err != nil {
		t.Fatal(err)
	}
	df := string(r.Dockerfile)
	_, runtime, ok := strings.Cut(df, "\nFROM alpine:3.24 AS runtime\n")
	if !ok {
		t.Fatalf("the runtime stage is not built from alpine:3.24:\n%s", df)
	}
	arg, upgrade := strings.Index(runtime, "\nARG FORGE_DATE="), strings.Index(runtime, "\nRUN apk --no-cache upgrade")
	if arg < 0 || upgrade < arg {
		t.Errorf("the runtime stage must declare FORGE_DATE and then upgrade its packages:\n%s", runtime)
	}
}

func TestRenderPackageManagers(t *testing.T) {
	pkg := `{"name":"x","main":"server.js","scripts":{"start":"node server.js"},"dependencies":{"express":"^4"}}`
	cases := []struct {
		name     string
		files    map[string]string
		contains []string
		absent   []string
		err      string
	}{
		{name: "pnpm", files: map[string]string{"package.json": pkg, "pnpm-lock.yaml": "lockfileVersion: 9\n", "server.js": ""},
			contains: []string{"corepack enable", "pnpm install --frozen-lockfile", "COPY pnpm-lock.yaml ./pnpm-lock.yaml", "/root/.local/share/pnpm/store"}},
		{name: "yarn-classic", files: map[string]string{"package.json": pkg, "yarn.lock": "# yarn lockfile v1\n", "server.js": ""},
			contains: []string{"corepack enable", "yarn install --frozen-lockfile"}},
		{name: "npm-no-lock", files: map[string]string{"package.json": pkg, "server.js": ""},
			contains: []string{"npm install --no-audit --no-fund"}, absent: []string{"npm ci"}},
		{name: "bun", files: map[string]string{"package.json": pkg, "bun.lockb": "x", "server.js": ""}, err: "bun is not supported"},
		{name: "postinstall-copies-all", files: map[string]string{"package.json": `{"main":"s.js","scripts":{"start":"node s.js","postinstall":"node scripts/x.js"},"dependencies":{"express":"^4"}}`, "package-lock.json": "{}", "s.js": ""},
			contains: []string{"install runs on the whole context"}, absent: []string{"Manifests first"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root, u := writeTree(t, c.files)
			r, err := Render(root, u)
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("err = %v, want it to contain %q", err, c.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			df := string(r.Dockerfile)
			for _, s := range c.contains {
				if !strings.Contains(df, s) {
					t.Errorf("lacks %q:\n%s", s, df)
				}
			}
			for _, s := range c.absent {
				if strings.Contains(df, s) {
					t.Errorf("has %q:\n%s", s, df)
				}
			}
			checkSound(t, r)
		})
	}
}

func TestRenderFrameworkStarts(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"sveltekit", map[string]string{"package.json": `{"scripts":{"build":"vite build"},"devDependencies":{"@sveltejs/kit":"^2","@sveltejs/adapter-node":"^5"}}`, "package-lock.json": "{}"},
			`CMD ["node", "build"]`},
		{"nuxt", map[string]string{"package.json": `{"scripts":{"build":"nuxt build"},"dependencies":{"nuxt":"^3"}}`, "package-lock.json": "{}"},
			`CMD ["node", ".output/server/index.mjs"]`},
		{"astro", map[string]string{"package.json": `{"scripts":{"build":"astro build"},"dependencies":{"astro":"^4","@astrojs/node":"^8"}}`, "package-lock.json": "{}", "astro.config.mjs": "export default {}"},
			`CMD ["node", "./dist/server/entry.mjs"]`},
		{"remix", map[string]string{"package.json": `{"scripts":{"build":"remix vite:build","start":"remix-serve ./build/server/index.js"},"dependencies":{"@remix-run/node":"^2","@remix-run/serve":"^2"}}`, "package-lock.json": "{}"},
			`CMD ["remix-serve", "./build/server/index.js"]`},
		{"nextjs-standalone", map[string]string{"package.json": `{"scripts":{"build":"next build"},"dependencies":{"next":"^15"}}`, "package-lock.json": "{}", "next.config.js": `module.exports = { output: "standalone" }`, "public/a.txt": "x"},
			`CMD ["node", "server.js"]`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root, u := writeTree(t, c.files)
			r, err := Render(root, u)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(r.Dockerfile), c.want) {
				t.Errorf("lacks %s:\n%s", c.want, r.Dockerfile)
			}
			checkSound(t, r)
		})
	}
}

func TestRenderRuby(t *testing.T) {
	root, u := writeTree(t, map[string]string{
		"Gemfile":       "source 'https://rubygems.org'\nruby '3.4.1'\ngem 'sinatra'\ngem 'puma'\n",
		"config.ru":     "require './app'\nrun Sinatra::Application\n",
		"app.rb":        "",
		".ruby-version": "3.4.1\n",
	})
	r, err := Render(root, u)
	if err != nil {
		t.Fatal(err)
	}
	df := string(r.Dockerfile)
	for _, s := range []string{"FROM ruby:3.4.1-slim AS build", "BUNDLE_WITHOUT=development:test", "bundle install", "bundle exec rackup -o 0.0.0.0 -p $PORT config.ru"} {
		if !strings.Contains(df, s) {
			t.Errorf("lacks %q:\n%s", s, df)
		}
	}
	checkSound(t, r)

	root, u = writeTree(t, map[string]string{
		"Gemfile":                       "source 'https://rubygems.org'\ngem 'rails', '~> 7.1'\ngem 'pg'\n",
		"Gemfile.lock":                  "",
		"config/application.rb":         "",
		"config/initializers/assets.rb": "",
	})
	r, err = Render(root, u)
	if err != nil {
		t.Fatal(err)
	}
	df = string(r.Dockerfile)
	for _, s := range []string{"libpq-dev", "libpq5", "assets:precompile", "RAILS_ENV=production", "bin/rails server -b 0.0.0.0 -p $PORT", "COPY Gemfile Gemfile.lock ./"} {
		if !strings.Contains(df, s) {
			t.Errorf("rails lacks %q:\n%s", s, df)
		}
	}
	checkSound(t, r)
}

func TestRenderRubyVersionFileBeforeInstall(t *testing.T) {
	for _, framework := range []string{"rack", "rails"} {
		for _, locked := range []bool{false, true} {
			t.Run(framework+"/locked="+strconv.FormatBool(locked), func(t *testing.T) {
				tree := map[string]string{
					"Gemfile":       "source 'https://rubygems.org'\nruby file: \".ruby-version\"\ngem 'puma'\n",
					".ruby-version": "3.4.1\n",
					"config.ru":     "run ->(_) { [200, {}, []] }\n",
				}
				manifest := "Gemfile"
				if locked {
					tree["Gemfile.lock"] = ""
					manifest += " Gemfile.lock"
				}
				if framework == "rails" {
					tree["config/application.rb"] = ""
				}
				root, u := writeTree(t, tree)
				r, err := Render(root, u)
				if err != nil {
					t.Fatal(err)
				}
				df := string(r.Dockerfile)
				copyAt := strings.Index(df, "COPY "+manifest+" .ruby-version ./")
				installAt := strings.Index(df, "bundle install")
				if copyAt < 0 || installAt < copyAt {
					t.Errorf("version file must be copied before bundle install:\n%s", df)
				}
				checkSound(t, r)
			})
		}
	}
}

// Bundler refuses a Ruby the Gemfile does not allow, so the image must be one it
// does; among those, one that still gets security fixes unless the app names
// another.
func TestRenderRubyVersion(t *testing.T) {
	if !rubyVersions[rubyDefault] {
		t.Errorf("the default Ruby %s gets no security fixes", rubyDefault)
	}
	const unfixed, exact, unknown = "no more security fixes", "asks for exactly", "no image line"
	for name, c := range map[string]struct {
		gemfile, file, tag, notice string
	}{
		"nothing named":                  {tag: rubyDefault},
		"padded exact patch":             {gemfile: "ruby ' 3.4.1 '", tag: "3.4.1", notice: exact},
		"padded exact line":              {gemfile: `ruby " 3.4 "`, tag: "3.4"},
		"padded open range":              {gemfile: "ruby '>= 3.4 '", tag: "3.4"},
		"padded pessimistic range":       {gemfile: "ruby '~> 3.4.1 '", tag: "3.4"},
		"padded range with upper bound":  {gemfile: "ruby '>= 3.2 ', '< 3.3 '", tag: "3.2", notice: unfixed},
		"open range":                     {gemfile: "ruby '>= 3.2'", tag: rubyDefault},
		"open range with a patch":        {gemfile: "ruby '>= 3.2.1'", tag: rubyDefault},
		"range within the major":         {gemfile: "ruby '~> 3.2'", tag: rubyDefault},
		"range within the line":          {gemfile: "ruby '~> 3.2.1'", tag: "3.2", notice: unfixed},
		"range above the default":        {gemfile: "ruby '>= 3.4'", tag: "3.4"},
		"range with an upper bound":      {gemfile: "ruby '>= 3.2', '< 3.3'", tag: "3.2", notice: unfixed},
		"another major":                  {gemfile: "ruby '~> 4.0'", tag: "4.0"},
		"exact patch":                    {gemfile: "ruby '3.4.1'", file: "3.4.1", tag: "3.4.1", notice: exact},
		"exact patch through the file":   {gemfile: `ruby file: ".ruby-version"`, file: "ruby-3.4.1", tag: "3.4.1", notice: exact},
		"file wins over a range":         {gemfile: "ruby '>= 3.2'", file: "3.4.1", tag: "3.4"},
		"file names an unsupported line": {file: "3.2.2", tag: "3.2", notice: unfixed},
		"line forge does not build":      {file: "2.7.8", tag: rubyDefault, notice: unknown},
	} {
		t.Run(name, func(t *testing.T) {
			tree := map[string]string{
				"Gemfile":   "source 'https://rubygems.org'\n" + c.gemfile + "\ngem 'puma'\n",
				"config.ru": "run ->(_) { [200, {}, []] }\n",
			}
			if c.file != "" {
				tree[".ruby-version"] = c.file + "\n"
			}
			root, u := writeTree(t, tree)
			r, err := Render(root, u)
			if err != nil {
				t.Fatal(err)
			}
			if n := strings.Count(string(r.Dockerfile), "FROM ruby:"+c.tag+"-slim AS "); n != 2 {
				t.Errorf("want ruby:%s-slim in both stages:\n%s", c.tag, r.Dockerfile)
			}
			for _, notice := range []string{unfixed, exact, unknown} {
				said := slices.ContainsFunc(r.Assumptions, func(s string) bool { return strings.Contains(s, notice) })
				if said != (notice == c.notice) {
					t.Errorf("says %q: %v, want %v: %q", notice, said, notice == c.notice, r.Assumptions)
				}
			}
		})
	}
}

func TestRenderGoMains(t *testing.T) {
	root, u := writeTree(t, map[string]string{
		"go.mod":          "module example.com/api\n\ngo 1.26\n",
		"cmd/api/main.go": "package main\nfunc main() {}\n",
		"cmd/ctl/main.go": "package main\nfunc main() {}\n",
	})
	r, err := Render(root, u)
	if err != nil {
		t.Fatal(err)
	}
	df := string(r.Dockerfile)
	if !strings.Contains(df, "-o /out/server ./cmd/api") || !strings.Contains(df, "golang:1.26-alpine") {
		t.Errorf("did not pick cmd/api on go 1.26:\n%s", df)
	}
	if !slices.ContainsFunc(r.Assumptions, func(s string) bool { return strings.Contains(s, "several main packages") }) {
		t.Errorf("no assumption naming the several mains: %q", r.Assumptions)
	}

	root, u = writeTree(t, map[string]string{"go.mod": "module example.com/x\n\ngo 1.99\n", "main.go": "package main\nfunc main() {}\n"})
	r, err = Render(root, u)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(r.Dockerfile), "golang:"+goLatestMinor+"-alpine") {
		t.Errorf("a go.mod newer than the image line must fall back to %s:\n%s", goLatestMinor, r.Dockerfile)
	}
}

// The go line of go.mod is a minimum: a line the Go project no longer fixes is
// built with the oldest one it does, and a supported one is built as asked.
func TestRenderGoBuildsWithASupportedLine(t *testing.T) {
	if goMinor(goLatestMinor)-goMinor(goOldestMinor) != 1 {
		t.Errorf("Go supports its two newest lines, not %s to %s", goOldestMinor, goLatestMinor)
	}
	const unsupported = "no longer supports"
	for _, c := range []struct {
		directive, line string
		assumed         bool
	}{
		{"go 1.13", goOldestMinor, true},
		{"go 1.23", goOldestMinor, true},
		{"go 1.25.3\n\ntoolchain go1.25.9", goOldestMinor, true},
		{"go " + goOldestMinor, goOldestMinor, false},
		{"go " + goOldestMinor + ".2", goOldestMinor, false},
		{"go " + goLatestMinor, goLatestMinor, false},
	} {
		t.Run(strings.ReplaceAll(c.directive, "\n", " "), func(t *testing.T) {
			root, u := writeTree(t, map[string]string{
				"go.mod":  "module example.com/x\n\n" + c.directive + "\n",
				"main.go": "package main\nfunc main() {}\n",
			})
			r, err := Render(root, u)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(r.Dockerfile), "golang:"+c.line+"-alpine AS build") {
				t.Errorf("not built with Go %s:\n%s", c.line, r.Dockerfile)
			}
			if got := slices.ContainsFunc(r.Assumptions, func(s string) bool { return strings.Contains(s, unsupported) }); got != c.assumed {
				t.Errorf("says the line is unsupported: %v, want %v: %q", got, c.assumed, r.Assumptions)
			}
		})
	}
}

func TestRenderRefusals(t *testing.T) {
	_, err := Render(".", stackdetect.Unit{Dir: ".", Build: stackdetect.Build{Kind: stackdetect.BuildDocker}})
	if err == nil || !strings.Contains(err.Error(), "template") {
		t.Errorf("a docker unit: err = %v", err)
	}
	_, err = Render(".", stackdetect.Unit{Dir: ".", Build: stackdetect.Build{Kind: stackdetect.BuildTemplate, Template: "cobol"}})
	if err == nil || !strings.Contains(err.Error(), `"cobol"`) {
		t.Errorf("an unknown template: err = %v", err)
	}
	root, u := writeTree(t, map[string]string{"go.mod": "module x\n\ngo 1.22\n", "main.go": "package main\nfunc main() {}\n"})
	if err := os.Remove(filepath.Join(root, "main.go")); err != nil {
		t.Fatal(err)
	}
	if _, err := Render(root, u); err == nil || !strings.Contains(err.Error(), "package main") {
		t.Errorf("a Go unit with no main: err = %v", err)
	}
}
