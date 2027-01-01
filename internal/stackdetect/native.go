package stackdetect

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"sort"
)

// The units a store or a CLI ships rather than a server forge runs: Supabase,
// Apple apps, Gradle builds, Deno.

func (s *scan) glob(pattern string) string {
	matches, _ := filepath.Glob(filepath.Join(s.abs, pattern))
	if len(matches) == 0 {
		return ""
	}
	sort.Strings(matches)
	return filepath.Base(matches[0])
}

const storeNote = "an app a store ships: forge never schedules it, so this records the version your pipeline shipped"

func detectSupabase(s *scan) (Unit, bool, string) {
	// supabase/config.toml: only in a top-level supabase/ directory.
	if s.dir != "supabase" || !s.file("config.toml") {
		return Unit{}, false, ""
	}
	u := s.unit("config.toml", "a Supabase project (database migrations and edge functions)", Stack{ID: "supabase", Language: "typescript", Framework: "Supabase"})
	u.Build = Build{Kind: BuildNone}
	u.Runtime = Runtime{Kind: RuntimeFunctions, Note: "deployed with the supabase CLI (the supabase.Functions preset); forge does not run it"}
	u.External = External{
		Build:  "supabase db push && supabase functions deploy",
		Hooks:  []string{supabaseDeployHook},
		Preset: supabasePreset,
	}
	return u, true, ""
}

func detectApple(s *scan) (Unit, bool, string) {
	type apple struct {
		stack Stack
		what  string
	}
	apps := []struct {
		marker string
		glob   bool
		detect func(*scan) string
		apple
		build string
	}{
		{marker: "Package.swift", apple: apple{Stack{ID: "swift-package", Language: "swift", Framework: "Swift package"}, "a Swift package (an iOS or macOS app)"}},
		{marker: "*.xcodeproj", glob: true, apple: apple{Stack{ID: "xcode", Language: "swift", Framework: "Xcode"}, "an Xcode project (an iOS or macOS app)"}},
		{marker: "*.xcworkspace", glob: true, apple: apple{Stack{ID: "xcode", Language: "swift", Framework: "Xcode"}, "an Xcode workspace (an iOS or macOS app)"}},
		// An iOS app whose .xcodeproj is generated and gitignored: XcodeGen's
		// project.yml, or Tuist's Project.swift.
		{marker: "project.yml", detect: xcodegenSpec, apple: apple{Stack{ID: "xcodegen", Language: "swift", Framework: "XcodeGen"}, "an XcodeGen spec (an iOS or macOS app; the .xcodeproj is generated from it)"}, build: "xcodegen generate && fastlane beta (an .ipa to TestFlight)"},
		{marker: "Project.swift", apple: apple{Stack{ID: "tuist", Language: "swift", Framework: "Tuist"}, "a Tuist project (an iOS or macOS app; the .xcodeproj is generated from it)"}, build: "tuist generate && fastlane beta (an .ipa to TestFlight)"},
	}
	for _, a := range apps {
		found := a.marker
		switch {
		case a.detect != nil:
			if found = a.detect(s); found == "" {
				continue
			}
		case a.glob:
			if found = s.glob(a.marker); found == "" {
				continue
			}
		case !s.file(a.marker):
			continue
		}
		u := s.unit(found, a.what, a.stack)
		u.Build = Build{Kind: BuildNone}
		u.Runtime = Runtime{Kind: RuntimeTool, Note: storeNote}
		u.External = externalFastlane
		if a.build != "" {
			u.External.Build = a.build
		}
		return u, true, ""
	}
	return Unit{}, false, ""
}

// xcodegenSpec is dir's XcodeGen spec (project.yml or project.yaml), "" when
// there is none. The name is generic, so the file must also read as one: a
// top-level `targets:` map and a target `platform:` XcodeGen knows.
func xcodegenSpec(s *scan) string {
	for _, name := range []string{"project.yml", "project.yaml"} {
		raw := s.read(name)
		if xcodegenTargets.MatchString(raw) && xcodegenPlatform.MatchString(raw) {
			return name
		}
	}
	return ""
}

var (
	xcodegenTargets  = regexp.MustCompile(`(?m)^targets:\s*$`)
	xcodegenPlatform = regexp.MustCompile(`(?m)^\s+platform:\s*\[?\s*(iOS|macOS|tvOS|watchOS|visionOS)\b`)
)

func detectGradle(s *scan) (Unit, bool, string) {
	marker := s.first("build.gradle.kts", "build.gradle")
	if marker == "" {
		return Unit{}, false, ""
	}
	u := s.unit(marker, "a Gradle build (an Android app or a JVM service)", Stack{ID: "gradle", Language: "java", Framework: "Gradle"})
	u.Build = Build{Kind: BuildShell, Command: "./gradlew build"}
	u.Runtime = Runtime{Kind: RuntimeService, Note: "an Android app is shipped by a store and a JVM service needs a Dockerfile: forge cannot tell which from build.gradle"}
	u.External = External{
		Build: "./gradlew bundleRelease, or fastlane deploy for an Android app",
		Hooks: []string{`deploy = ["fastlane", "deploy"]`},
	}
	return u, true, ""
}

func detectDeno(s *scan) (Unit, bool, string) {
	marker := s.first("deno.json", "deno.jsonc")
	if marker == "" {
		return Unit{}, false, ""
	}
	u := s.unit(marker, "a Deno app", Stack{ID: "deno", Language: "typescript", Framework: "Deno"})
	u.Build = Build{Kind: BuildNone}
	u.Runtime = Runtime{Kind: RuntimeService, Note: "add a Dockerfile and forge builds and hosts it"}
	u.External = External{Build: "deployctl deploy", Hooks: []string{`deploy = ["deployctl", "deploy"]`}}
	return u, true, ""
}

func detectDenoFunctions(s *scan) (Unit, bool, string) {
	marker := denoFunctionsLayout(s)
	if marker == "" {
		return Unit{}, false, ""
	}
	// Supabase Edge Functions kept outside a supabase/ directory (a
	// backend/functions/<name>/index.ts the deploy script stages as
	// supabase/functions), or in one with no config.toml.
	u := s.unit(marker, "Deno edge functions (the Supabase Edge Functions layout, functions/<name>/index.ts)", Stack{ID: "deno-functions", Language: "typescript", Framework: "Deno edge functions"})
	u.Build = Build{Kind: BuildNone}
	u.Runtime = Runtime{Kind: RuntimeFunctions, Note: "deployed with the supabase CLI (the supabase.Functions preset); forge does not run it"}
	u.External = External{
		Build:  "supabase functions deploy --yes (with this directory's functions/ as supabase/functions)",
		Hooks:  []string{supabaseDeployHook},
		Preset: supabasePreset,
	}
	return u, true, ""
}

// denoFunctionsLayout is the first functions/<name>/index.ts under the
// directory that is a Deno entry point (it calls Deno.serve or reads
// Deno.env), "" when there is none.
func denoFunctionsLayout(s *scan) string {
	matches, _ := filepath.Glob(filepath.Join(s.abs, "functions", "*", "index.ts"))
	sort.Strings(matches)
	for _, m := range matches {
		raw, err := os.ReadFile(m) //nolint:gosec // the repo's own source
		if err != nil {
			continue
		}
		if bytes.Contains(raw, []byte("Deno.serve")) || bytes.Contains(raw, []byte("Deno.env")) {
			rel, _ := filepath.Rel(s.abs, m)
			return filepath.ToSlash(rel)
		}
	}
	return ""
}
