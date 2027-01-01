// Package stackdetect reads a repository's file names and small manifests and
// says what each build unit in it is: its stack (language and framework), the
// build forge suggests for it, and how it runs (a static site, a service, a
// worker, a tool, functions), with the port and start command it can read or
// has to guess, and whether Reliant Cloud runs it with no further
// configuration today.
//
// It is the one detector shared by `forge project new --kind any` and
// `--kind observe` (internal/cli adapts it to workloads), by `forge project
// detect`, and, later, by zero-config remote builds, which consume the
// `forge.detect/v1` JSON document ([Report]).
//
// What it never does: run a tool, or stand in for one. It reads which files
// exist, a package.json, a Cargo.toml or a pyproject.toml, and the few lines
// of a framework's config that name its build shape (Next's `output`, Astro's
// `output`, the SvelteKit adapter). Where a value is a guess (a port, a start
// command a framework conventionally uses) it says so, in [Runtime.PortSource]
// and [Runtime.StartSource]; it never presents a guess as detected.
//
// A unit is the repository root, a top-level directory (hidden directories
// and [SkipDir] ones are never units), or a workspace member the root
// declares at any depth (apps/web; see workspace.go). A Dockerfile wins;
// otherwise the first marker that matches names the unit.
//
//forge:exclude-contract: a pure read of a directory tree into a plain data document; nothing substitutes it and its only collaborator is the filesystem
package stackdetect

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Schema is the version of the document [Report] encodes.
const Schema = "forge.detect/v1"

// Build kinds: how forge would build the unit.
const (
	// BuildDocker: a Dockerfile; forge builds and pushes the image.
	BuildDocker = "docker"
	// BuildTemplate: no Dockerfile in the repository; forge builds the
	// image from the Dockerfile it maintains for the stack (Build.Template),
	// with the unit's directory as the context. `forge project dockerfile`
	// prints it, and writes it into the repository with --write.
	BuildTemplate = "template"
	// BuildShell: a command run in the unit's directory, which forge does not
	// run for the unit today (the suggested command, not a detected build).
	BuildShell = "shell"
	// BuildFrontend: forge's static frontend build (install, `npm run build`,
	// publish the output directory).
	BuildFrontend = "frontend"
	// BuildNone: nothing forge builds (an app a store ships, a site that is
	// already built).
	BuildNone = "none"
)

// Runtime kinds: how the unit runs.
const (
	RuntimeStatic    = "static"
	RuntimeService   = "service"
	RuntimeWorker    = "worker"
	RuntimeTool      = "tool"
	RuntimeFunctions = "functions"
)

// Where a port came from.
const (
	// PortDockerfileExpose is the Dockerfile's EXPOSE: detected.
	PortDockerfileExpose = "dockerfile_expose"
	// PortDockerfileEnv is the Dockerfile's `ENV PORT`: detected.
	PortDockerfileEnv = "dockerfile_env_port"
	// PortGuess is the framework's conventional port, read from nothing in
	// the repository: a guess.
	PortGuess = "framework_default_guess"
)

// Where a start command came from.
const (
	StartDockerfileCmd = "dockerfile_cmd"
	StartPackageScript = "package_json_scripts_start"
	StartPackageMain   = "package_json_main"
	StartProcfile      = "procfile_web"
	StartCargoBin      = "cargo_package_name"
	// StartGuess is the command the framework conventionally uses, read from
	// nothing in the repository: a guess.
	StartGuess = "framework_default_guess"
)

// Unit is one build unit of a repository.
type Unit struct {
	// Dir is where it lives, relative to the scanned root ("." for the root).
	Dir string `json:"dir"`
	// Marker is the file that identified it, relative to the scanned root.
	Marker string `json:"marker"`
	// What is a short description of what the marker says it is.
	What string `json:"what"`
	// Stack names the language and framework.
	Stack Stack `json:"stack"`
	// Build is the build forge suggests.
	Build Build `json:"build"`
	// Runtime is how the unit runs.
	Runtime Runtime `json:"runtime"`
	// Notes are caveats of the detection itself (a config it could not read,
	// an adapter that may change the build shape).
	Notes []string `json:"notes,omitempty"`
	// External is how the unit is built and deployed outside forge, for the
	// record-only declaration `--kind any` writes.
	External External `json:"external"`
	// Workspace is the monorepo workspace the unit is a member of (nil for
	// none): the root's package.json workspaces, pnpm-workspace.yaml,
	// Cargo [workspace], go.work, Nx or Lerna.
	Workspace *Workspace `json:"workspace,omitempty"`
}

// Stack is the language and framework of a unit.
type Stack struct {
	// ID is one of: nextjs-static, nextjs, astro, vite, sveltekit, remix,
	// nuxt, eleventy, hugo, html, node, django, fastapi, flask, python,
	// rails, ruby, go, rust, docker, supabase, xcode, xcodegen, tuist,
	// swift-package, gradle, deno, deno-functions.
	ID        string `json:"id"`
	Language  string `json:"language"`
	Framework string `json:"framework"`
}

// Build is the build forge suggests for a unit.
type Build struct {
	// Kind is docker, template, shell, frontend or none.
	Kind string `json:"kind"`
	// Dockerfile (relative to the scanned root) and Context (a directory
	// relative to the scanned root, "." for the root) are set for docker;
	// Context alone for template.
	Dockerfile string `json:"dockerfile,omitempty"`
	Context    string `json:"context,omitempty"`
	// Template names the Dockerfile forge maintains for the unit's stack
	// (one of DockerTemplates), set for a template build.
	Template string `json:"template,omitempty"`
	// Command is the build command, run in the unit's directory.
	Command string `json:"command,omitempty"`
	// Output is the static output directory, relative to the unit's directory.
	Output string `json:"output,omitempty"`
	// FrontendType (nextjs or vite) and AssetDir (relative to Output) are
	// the forge.Frontend declaration a build of kind frontend publishes under.
	FrontendType string `json:"frontend_type,omitempty"`
	AssetDir     string `json:"asset_dir,omitempty"`
	// PackageManager is the JavaScript package manager the unit's lockfile
	// or packageManager field names.
	PackageManager string `json:"package_manager,omitempty"`
}

// Runtime is how a unit runs, and whether Reliant Cloud runs it today.
type Runtime struct {
	// Kind is static, service, worker, tool or functions.
	Kind string `json:"kind"`
	// Port is the port it listens on (0: none, or unknown). PortSource says
	// whether it was detected or guessed.
	Port       int    `json:"port,omitempty"`
	PortSource string `json:"port_source,omitempty"`
	// Start is the command that serves it ("" when unknown); StartSource
	// says where it came from.
	Start       string `json:"start,omitempty"`
	StartSource string `json:"start_source,omitempty"`
	// Hosted is whether Reliant Cloud runs the unit with no further
	// configuration today: a Dockerfile, or a static build forge publishes
	// (a Next.js static export, a Vite app). False otherwise, and Note says
	// what is missing.
	Hosted bool   `json:"hosted"`
	Note   string `json:"note,omitempty"`
}

// External is how a unit is built and deployed outside forge.
type External struct {
	// Build is an example of how teams build and ship it.
	Build string `json:"build,omitempty"`
	// Hooks are commented forge.OnExternal hook examples for its deploy tool.
	Hooks []string `json:"hooks,omitempty"`
	// Preset is a forge.platforms preset that drives its deploy tool, as a
	// commented KCL binding ("" when forge has none).
	Preset string `json:"preset,omitempty"`
}

// Report is the `forge.detect/v1` document: what Detect found in a root.
type Report struct {
	Schema string `json:"schema"`
	// Root is the absolute path that was scanned.
	Root string `json:"root"`
	// Units are the build units: the root first, then each top-level
	// directory in name order, then each nested workspace member in path
	// order.
	Units []Unit `json:"units"`
	// Skipped says what was passed over, and why.
	Skipped []string `json:"skipped"`
}

// NewReport wraps a detection in its versioned document; the slices are never
// nil, so they encode as [].
func NewReport(root string, units []Unit, skipped []string) Report {
	if units == nil {
		units = []Unit{}
	}
	if skipped == nil {
		skipped = []string{}
	}
	return Report{Schema: Schema, Root: root, Units: units, Skipped: skipped}
}

// skipDirs are top-level directories that never hold a unit of their own:
// dependencies, build output, fixtures.
var skipDirs = map[string]bool{
	"node_modules": true, "vendor": true, "deploy": true, "dist": true, "build": true, "out": true,
	"target": true, "venv": true, "testdata": true, "examples": true,
}

// SkipDir reports a top-level directory name that is never a unit: hidden
// directories, dependencies, build output and fixtures.
func SkipDir(name string) bool {
	return strings.HasPrefix(name, ".") || skipDirs[name]
}

// Detect lists root's build units (the root first, then each top-level
// directory in name order, then each nested workspace member the root
// declares, in path order) and what it passed over, with why.
func Detect(root string) (units []Unit, skipped []string) {
	dirs := []string{"."}
	if entries, err := os.ReadDir(root); err == nil {
		for _, e := range entries {
			if e.IsDir() && !SkipDir(e.Name()) {
				dirs = append(dirs, e.Name())
			}
		}
	}
	ws := readWorkspaces(root)
	for _, m := range ws.members {
		if !slices.Contains(dirs, m) {
			dirs = append(dirs, m)
		}
	}
	for _, dir := range dirs {
		u, found, why := unitAt(root, dir)
		kind := ws.kind[dir]
		switch {
		case found && kind != "":
			if lib := workspaceLibrary(u); lib != "" {
				skipped = append(skipped, dir+"/ is a library of the "+kind+" workspace ("+lib+"), not a unit")
				continue
			}
			markWorkspaceMember(&u, Workspace{Kind: kind, Root: ".", Tools: ws.tools})
			units = append(units, u)
		case found:
			units = append(units, u)
		case why != "":
			skipped = append(skipped, why)
		}
	}
	return units, skipped
}

// scan is one candidate directory.
type scan struct {
	root string
	dir  string // "." for the root
	abs  string
}

func newScan(root, dir string) *scan {
	return &scan{root: root, dir: dir, abs: filepath.Join(root, filepath.FromSlash(dir))}
}

// rel is name's path relative to the scanned root.
func (s *scan) rel(name string) string {
	if s.dir == "." {
		return filepath.ToSlash(name)
	}
	return filepath.ToSlash(filepath.Join(s.dir, name))
}

func (s *scan) file(name string) bool {
	fi, err := os.Stat(filepath.Join(s.abs, filepath.FromSlash(name)))
	return err == nil && !fi.IsDir()
}

func (s *scan) dirExists(name string) bool {
	fi, err := os.Stat(filepath.Join(s.abs, filepath.FromSlash(name)))
	return err == nil && fi.IsDir()
}

// first is the first of names that is a file here, "" when none is.
func (s *scan) first(names ...string) string {
	for _, n := range names {
		if s.file(n) {
			return n
		}
	}
	return ""
}

func (s *scan) read(name string) string {
	raw, err := os.ReadFile(filepath.Join(s.abs, filepath.FromSlash(name))) //nolint:gosec // the repo's own manifest
	if err != nil {
		return ""
	}
	return string(raw)
}

// unit starts a Unit for this directory from its marker.
func (s *scan) unit(marker, what string, stack Stack) Unit {
	return Unit{Dir: s.dir, Marker: s.rel(marker), What: what, Stack: stack}
}

// detector inspects one directory: found says it named a unit; why, with
// found false, says it recognized the directory and passed over it (the
// remaining detectors do not run).
type detector func(s *scan) (u Unit, found bool, why string)

// detectors, in the order a directory is checked: the first that matches
// names the unit.
var detectors = []detector{
	detectDockerfile,
	detectSupabase,
	detectApple,
	detectGradle,
	detectDeno,
	detectDenoFunctions,
	detectHugo,
	// Rails and Django own a package.json for their assets: their own
	// markers decide before the Node one does.
	detectRails,
	detectDjango,
	detectNode,
	detectPython,
	detectRuby,
	detectGo,
	detectRust,
	detectHTML,
}

// unitAt reads one candidate directory. found is false when it is no unit;
// why then says what was passed over, "" when there was nothing to pass over.
func unitAt(root, dir string) (u Unit, found bool, why string) {
	s := newScan(root, dir)
	for _, d := range detectors {
		if u, found, why := d(s); found || why != "" {
			return u, found, why
		}
	}
	return Unit{}, false, ""
}

// MarkerNames lists the files and layouts Detect recognizes, for the refusal
// that found none.
func MarkerNames() string {
	return strings.Join(markerNames, ", ")
}

var markerNames = []string{
	"a Dockerfile", "supabase/config.toml", "Package.swift", "*.xcodeproj", "*.xcworkspace", "project.yml", "Project.swift",
	"build.gradle.kts", "build.gradle", "deno.json", "deno.jsonc", "functions/<name>/index.ts",
	"hugo.toml", "package.json", "pyproject.toml", "requirements.txt", "manage.py", "Gemfile", "config.ru", "go.mod", "Cargo.toml", "index.html",
}

// Summary is the unit's build and runtime in one line, for a human.
func (u Unit) Summary() string {
	return fmt.Sprintf("build: %s; runtime: %s", u.Build.Summary(), u.Runtime.Summary())
}

// Summary is the build in a few words.
func (b Build) Summary() string {
	switch b.Kind {
	case BuildDocker:
		return "Dockerfile " + b.Dockerfile
	case BuildTemplate:
		return "forge's " + b.Template + " Dockerfile (no Dockerfile in the repository)"
	case BuildFrontend, BuildShell:
		s := b.Command
		if s == "" {
			s = b.Kind
		}
		if b.Output != "" {
			s += " → " + strings.TrimSuffix(b.Output, "/") + "/"
		}
		return s
	}
	return "none (forge builds nothing for it)"
}

// Summary is the runtime in a few words.
func (r Runtime) Summary() string {
	s := r.Kind
	if r.Port > 0 {
		s += fmt.Sprintf(" on :%d", r.Port)
		if r.PortSource == PortGuess {
			s += " (a guess)"
		}
	}
	if r.Hosted {
		return s + ", hosted by Reliant Cloud with no further config"
	}
	return s + ", not hosted zero-config"
}
