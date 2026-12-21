package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// The build units of a repo in any language, for `project new --in-place
// --kind any` (one workload each) and `--kind observe` (one entry each in
// the env document's record-only `workloads:`).
//
// A unit is the repo root or a top-level directory (the directories --kind
// app reads Dockerfiles from: skipAppDir and hidden ones are never units)
// holding a Dockerfile or a build manifest. Detection reads file names and,
// for a package.json at the root, its `workspaces`; it never runs a tool or
// parses a build file beyond that ("never stand in for another tool").

// buildUnit is one deployable or shippable thing in the repo.
type buildUnit struct {
	// Name is its workload name (a DNS label): the project's for the root,
	// the directory's otherwise.
	Name string
	// Dir is where it lives, relative to the root ("" = the root).
	Dir string
	// Marker is the file that identified it (relative to the root), and
	// What a short description of what that file says it is.
	Marker string
	What   string
	// Dockerfile is the Dockerfile it builds from (relative to the root),
	// "" when it has none: forge then builds nothing for it.
	Dockerfile string
	// Kind is the workload kind: service; worker for a Dockerfile'd unit
	// that listens on nothing and is named like one; tool for an app a
	// store ships.
	Kind string
	// Port is the port its Dockerfile EXPOSEs (0: none).
	Port int
	// Hooks are commented OnExternal hook examples for its deploy tool;
	// Build an example of how the team builds it outside forge.
	Hooks []string
	Build string
	// Preset is a forge.platforms preset that drives its deploy tool, as a
	// commented KCL binding ("" when forge has none).
	Preset string
}

// unitMarker is a build manifest and what it says about the unit.
type unitMarker struct {
	// file is the manifest's name, or a glob (*.xcodeproj).
	file string
	what string
	// build is how such a unit is usually built and shipped outside forge;
	// hooks an OnExternal deploy hook for it (argv, KCL list syntax);
	// preset the forge.platforms preset for its deploy tool, if any.
	build  string
	hooks  []string
	preset string
	// kind is the workload kind when it is not a service: "tool" for an
	// app a store ships, which forge never schedules.
	kind string
	// detect, when set, replaces the name test for a marker whose name
	// alone says too little (project.yml) or that is a layout rather than a
	// file (functions/<name>/index.ts): it returns the matching file,
	// relative to dir, or "".
	detect func(dir string) string
}

// The presets the markers name, as the commented binding --kind any writes
// into each env's main.k.
const (
	supabasePreset   = `supabase.Functions {project_ref = "<ref>"}  # import forge.platforms.supabase; forge skill load deploy/external`
	testflightPreset = `testflight.Upload {apple_id = "<id>", bundle_id = "<bundle id>", ...}  # import forge.platforms.testflight; the build declares its .ipa (forge skill load deploy/external)`
)

// supabaseDeployHook is the bare CLI hook for a Supabase unit. --yes because a
// hook runs with no terminal: Supabase CLI 3 refuses a hosted change it cannot
// confirm ("Re-run with --yes"), and CLI 2 accepts the flag too.
const supabaseDeployHook = `deploy = ["supabase", "functions", "deploy", "--yes"]`

// unitMarkers, in the order a directory is checked: the first that matches
// names the unit.
var unitMarkers = []unitMarker{
	// supabase/config.toml: only in a top-level supabase/ directory.
	{file: "config.toml", what: "a Supabase project (database migrations and edge functions)",
		build: "supabase db push && supabase functions deploy", hooks: []string{supabaseDeployHook}, preset: supabasePreset},
	{file: "Package.swift", kind: "tool", what: "a Swift package (an iOS or macOS app)",
		build: "fastlane beta (an .ipa to TestFlight)", hooks: []string{`deploy = ["fastlane", "beta"]`}, preset: testflightPreset},
	{file: "*.xcodeproj", kind: "tool", what: "an Xcode project (an iOS or macOS app)",
		build: "fastlane beta (an .ipa to TestFlight)", hooks: []string{`deploy = ["fastlane", "beta"]`}, preset: testflightPreset},
	{file: "*.xcworkspace", kind: "tool", what: "an Xcode workspace (an iOS or macOS app)",
		build: "fastlane beta (an .ipa to TestFlight)", hooks: []string{`deploy = ["fastlane", "beta"]`}, preset: testflightPreset},
	// An iOS app whose .xcodeproj is generated and gitignored: XcodeGen's
	// project.yml, or Tuist's Project.swift.
	{file: "project.yml", kind: "tool", detect: xcodegenSpec, what: "an XcodeGen spec (an iOS or macOS app; the .xcodeproj is generated from it)",
		build: "xcodegen generate && fastlane beta (an .ipa to TestFlight)", hooks: []string{`deploy = ["fastlane", "beta"]`}, preset: testflightPreset},
	{file: "Project.swift", kind: "tool", what: "a Tuist project (an iOS or macOS app; the .xcodeproj is generated from it)",
		build: "tuist generate && fastlane beta (an .ipa to TestFlight)", hooks: []string{`deploy = ["fastlane", "beta"]`}, preset: testflightPreset},
	{file: "build.gradle.kts", what: "a Gradle build (an Android app or a JVM service)",
		build: "./gradlew bundleRelease, or fastlane deploy for an Android app", hooks: []string{`deploy = ["fastlane", "deploy"]`}},
	{file: "build.gradle", what: "a Gradle build (an Android app or a JVM service)",
		build: "./gradlew bundleRelease, or fastlane deploy for an Android app", hooks: []string{`deploy = ["fastlane", "deploy"]`}},
	{file: "deno.json", what: "a Deno app", build: "deployctl deploy", hooks: []string{`deploy = ["deployctl", "deploy"]`}},
	{file: "deno.jsonc", what: "a Deno app", build: "deployctl deploy", hooks: []string{`deploy = ["deployctl", "deploy"]`}},
	// Supabase Edge Functions kept outside a supabase/ directory (a
	// backend/functions/<name>/index.ts the deploy script stages as
	// supabase/functions), or in one with no config.toml.
	{file: "functions/<name>/index.ts", detect: denoFunctionsLayout, what: "Deno edge functions (the Supabase Edge Functions layout, functions/<name>/index.ts)",
		build: "supabase functions deploy --yes (with this directory's functions/ as supabase/functions)", hooks: []string{supabaseDeployHook}, preset: supabasePreset},
	{file: "package.json", what: "a Node.js app", build: "your platform's CLI (vercel deploy --prod, netlify deploy --prod, fly deploy)",
		hooks: []string{`deploy = ["vercel", "deploy", "--prod"]`}},
	{file: "pyproject.toml", what: "a Python app", build: "your platform's CLI (fly deploy, gcloud run deploy)",
		hooks: []string{`deploy = ["fly", "deploy"]`}},
	{file: "requirements.txt", what: "a Python app", build: "your platform's CLI (fly deploy, gcloud run deploy)",
		hooks: []string{`deploy = ["fly", "deploy"]`}},
	{file: "Gemfile", what: "a Ruby app", build: "your platform's CLI (kamal deploy, fly deploy)", hooks: []string{`deploy = ["kamal", "deploy"]`}},
	{file: "go.mod", what: "a Go module", build: "your platform's CLI (fly deploy, gcloud run deploy)", hooks: []string{`deploy = ["fly", "deploy"]`}},
}

// dockerHooks are the OnExternal hook examples of a unit with a Dockerfile:
// forge builds and pushes the image, and the hook ships the digest.
var dockerHooks = []string{`deploy = ["helm", "upgrade", "--install", "<release>", "./chart", "--set", "image.ref=$FORGE_IMAGE", "--wait"]`}

// detectUnits lists root's build units (the root first, then each top-level
// directory in name order) and what it passed over, with why.
func detectUnits(root, project string) (units []buildUnit, skipped []string) {
	if u, ok, why := unitAt(root, "", project); ok {
		units = append(units, u)
	} else if why != "" {
		skipped = append(skipped, why)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return units, skipped
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || skipAppDir[e.Name()] {
			continue
		}
		if u, ok, why := unitAt(root, e.Name(), project); ok {
			units = append(units, u)
		} else if why != "" {
			skipped = append(skipped, why)
		}
	}
	dedupeUnitNames(units)
	return units, skipped
}

// unitAt reads one candidate directory. ok is false when it is no unit; why
// then says what was passed over, "" when there was nothing to pass over.
func unitAt(root, dir, project string) (u buildUnit, ok bool, why string) {
	abs := filepath.Join(root, dir)
	rel := func(name string) string { return filepath.ToSlash(filepath.Join(dir, name)) }
	u = buildUnit{Dir: dir, Kind: "service", Name: workloadName(dir)}
	if dir == "" {
		u.Name = workloadName(project)
	}
	if fileExists(filepath.Join(abs, "Dockerfile")) {
		u.Marker, u.Dockerfile, u.What = rel("Dockerfile"), rel("Dockerfile"), "a Dockerfile"
		u.Hooks = dockerHooks
		if facts, err := parseDockerfile(filepath.Join(abs, "Dockerfile"), ""); err == nil {
			if len(facts.expose) > 0 {
				u.Port = facts.expose[0]
			} else if dir != "" && looksLikeWorker(u.Name, facts.cmdRaw) {
				u.Kind = "worker"
			}
		}
		return u, true, ""
	}
	for _, m := range unitMarkers {
		if m.file == "config.toml" && dir != "supabase" {
			continue
		}
		found := m.file
		if m.detect != nil {
			if found = m.detect(abs); found == "" {
				continue
			}
		} else if strings.Contains(m.file, "*") {
			matches, _ := filepath.Glob(filepath.Join(abs, m.file))
			if len(matches) == 0 {
				continue
			}
			found = filepath.Base(matches[0])
		} else if !fileExists(filepath.Join(abs, filepath.FromSlash(m.file))) {
			continue
		}
		if m.file == "package.json" && dir == "" && packageJSONHasWorkspaces(filepath.Join(abs, "package.json")) {
			return buildUnit{}, false, "package.json at the root declares workspaces: a monorepo root, not a unit (its packages are found by directory)"
		}
		u.Marker, u.What, u.Build, u.Hooks, u.Preset = rel(found), m.what, m.build, m.hooks, m.preset
		if m.kind != "" {
			u.Kind = m.kind
		}
		return u, true, ""
	}
	return buildUnit{}, false, ""
}

// unitMarkerNames lists what detectUnits recognizes, for the refusal that
// found none: every marker's file, in order.
func unitMarkerNames() string {
	names := []string{"a Dockerfile"}
	for _, m := range unitMarkers {
		if m.file == "config.toml" {
			names = append(names, "supabase/config.toml")
			continue
		}
		names = append(names, m.file)
	}
	return strings.Join(names, ", ")
}

// xcodegenSpec is dir's XcodeGen spec (project.yml or project.yaml), "" when
// there is none. The name is generic, so the file must also read as one: a
// top-level `targets:` map and a target `platform:` XcodeGen knows.
func xcodegenSpec(dir string) string {
	for _, name := range []string{"project.yml", "project.yaml"} {
		raw, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // the repo's own manifest
		if err != nil {
			continue
		}
		if xcodegenTargets.Match(raw) && xcodegenPlatform.Match(raw) {
			return name
		}
	}
	return ""
}

var (
	xcodegenTargets  = regexp.MustCompile(`(?m)^targets:\s*$`)
	xcodegenPlatform = regexp.MustCompile(`(?m)^\s+platform:\s*\[?\s*(iOS|macOS|tvOS|watchOS|visionOS)\b`)
)

// denoFunctionsLayout is the first functions/<name>/index.ts under dir that
// is a Deno entry point (it calls Deno.serve or reads Deno.env), "" when
// there is none: the Supabase Edge Functions layout, wherever it lives.
func denoFunctionsLayout(dir string) string {
	matches, _ := filepath.Glob(filepath.Join(dir, "functions", "*", "index.ts"))
	sort.Strings(matches)
	for _, m := range matches {
		raw, err := os.ReadFile(m) //nolint:gosec // the repo's own source
		if err != nil {
			continue
		}
		if bytes.Contains(raw, []byte("Deno.serve")) || bytes.Contains(raw, []byte("Deno.env")) {
			rel, _ := filepath.Rel(dir, m)
			return filepath.ToSlash(rel)
		}
	}
	return ""
}

// packageJSONHasWorkspaces reports a package.json that declares workspaces
// (npm, yarn, pnpm's package.json form, bun).
func packageJSONHasWorkspaces(path string) bool {
	raw, err := os.ReadFile(path) //nolint:gosec // the repo's own manifest
	if err != nil {
		return false
	}
	var pkg struct {
		Workspaces json.RawMessage `json:"workspaces"`
	}
	if json.Unmarshal(raw, &pkg) != nil {
		return false
	}
	w := strings.TrimSpace(string(pkg.Workspaces))
	return w != "" && w != "null" && w != "[]" && w != "{}"
}

// dedupeUnitNames makes names and their KCL identifiers unique, appending
// -2, -3, … without taking another unit's original name or identifier.
func dedupeUnitNames(units []buildUnit) {
	reservedNames, reservedIdents := map[string]bool{}, map[string]bool{}
	for _, u := range units {
		reservedNames[u.Name] = true
		reservedIdents[workloadIdent(u.Name)] = true
	}
	usedNames, usedIdents := map[string]bool{}, map[string]bool{}
	for i := range units {
		base := units[i].Name
		name := base
		if usedNames[name] || usedIdents[workloadIdent(name)] {
			for suffix := 2; ; suffix++ {
				name = fmt.Sprintf("%s-%d", base, suffix)
				if !reservedNames[name] && !reservedIdents[workloadIdent(name)] {
					break
				}
			}
		}
		units[i].Name = name
		usedNames[name], usedIdents[workloadIdent(name)] = true, true
		reservedNames[name], reservedIdents[workloadIdent(name)] = true, true
	}
}

// unitSummary is the one-line description of u the detection summary prints.
func unitSummary(u buildUnit) string {
	where := "the root"
	if u.Dir != "" {
		where = u.Dir + "/"
	}
	s := fmt.Sprintf("%s (%s, at %s): %s, from %s", u.Name, u.Kind, where, u.What, u.Marker)
	if u.Port > 0 {
		s += fmt.Sprintf(", port %d", u.Port)
	}
	return s
}
