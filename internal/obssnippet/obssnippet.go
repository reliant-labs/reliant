// Package obssnippet is the per-language OpenTelemetry bootstrap `forge obs
// init --lang` prints or writes: one embedded source file per language that
// sets the attribute contract Reliant's views key on (service.name,
// service.version, deployment.environment.name) and bridges the language's
// logger to OTLP logs, so a caught exception becomes an ERROR log record with
// exception.* and code.function.name, which is what issues group.
//
// The files under snippets/ are the source of truth: the monitoring-only skill
// and the CLI both point at what this package renders, so copy and code cannot
// drift. Every language here was run against a local OTLP receiver and the
// records it sent inspected, except Android's, which was compiled into an app
// but not run on a device (no emulator where it was written).
//
//forge:exclude-contract: embedded per-language snippet files and pure renderers over them; the exported methods are on the Lang record, and nothing substitutes it
package obssnippet

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

//go:embed snippets
var snippets embed.FS

// servicePlaceholder is the one value rendering substitutes: the service.name
// the file falls back to when OTEL_SERVICE_NAME is unset.
const servicePlaceholder = "@@SERVICE@@"

// Lang is one language's snippet.
type Lang struct {
	// Name is the --lang value: one of Languages.
	Name string
	// Path is where --write puts the file, relative to the directory it runs
	// in; use PathIn for the one that depends on the project's layout.
	Path string
	// Install is what the file's imports need.
	Install string
	// Use is how the app loads it; {file} is the written file's name.
	Use string
	// Then is what to configure once the file is in, for a language that
	// does not read the OTEL_* variables `forge obs init` prints (an app on a
	// phone sends to a relay); "" for the rest.
	Then string
	// Executable says the file is a script run directly (0755).
	Executable bool

	template string
}

var langs = []Lang{
	{
		Name:     "android",
		Path:     "Telemetry.kt",
		Install:  `in the app module's build.gradle.kts: implementation(platform("io.opentelemetry.android:opentelemetry-android-bom:1.9.0-alpha")) and implementation("io.opentelemetry.android:android-agent") (1.9.0 needs compileSdk 37)`,
		Use:      "first in Application.onCreate: Telemetry.start(this, relay = BuildConfig.OTEL_RELAY_URL, environment = BuildConfig.DEPLOY_ENV); report caught errors with Telemetry.error(\"message\", e, group = \"area.failure\")",
		Then:     "give it the env name and the base URL it exports to as BuildConfig fields per build type (AGP 8+ generates BuildConfig only with buildFeatures { buildConfig = true }): on Reliant Cloud the endpoint `forge obs client-key <env> <app>` prints (a publishable app key, forge.ClientApp), else your relay, an OpenTelemetry Collector you run that holds the ingest token; the token never ships in an APK. A relay on plain http, such as a dev relay at http://10.0.2.2 from the emulator, needs a debug-only network security config that permits cleartext to that host, or Android refuses every export (forge skill load observability/instrument)",
		template: "snippets/android/Telemetry.kt.tmpl",
	},
	{
		Name:     "deno",
		Path:     "telemetry.ts",
		Install:  "nothing: it uses fetch only (Deno, Deno Deploy, Supabase Edge Functions)",
		Use:      `wrap each handler: Deno.serve(serve("/orders/:id", handler)) with serve and logError imported from {file}; log caught errors with logError("message", err, "area.failure")`,
		template: "snippets/deno/telemetry.ts.tmpl",
	},
	{
		Name:     "dotnet",
		Path:     "Observability.cs",
		Install:  "dotnet add package OpenTelemetry && dotnet add package OpenTelemetry.Exporter.OpenTelemetryProtocol",
		Use:      "build the logger factory with Observability.CreateLoggerFactory(out var tracing) and dispose tracing on exit; for ASP.NET Core use the builder lines at the end of the file",
		template: "snippets/dotnet/Observability.cs.tmpl",
	},
	{
		Name:     "go",
		Path:     "internal/observability/observability.go",
		Install:  "go mod tidy",
		Use:      "in main: shutdown, err := observability.Setup(ctx); defer shutdown(ctx); log failures with observability.LogError(ctx, msg, err)",
		template: "snippets/go/observability.go.tmpl",
	},
	{
		Name:       "java",
		Path:       "otel-java.sh",
		Install:    "download opentelemetry-javaagent.jar, pinned, from github.com/open-telemetry/opentelemetry-java-instrumentation/releases, next to otel-java.sh (or set OTEL_JAVAAGENT)",
		Use:        `start the JVM through it: ./{file} -jar app.jar (a Dockerfile: ENTRYPOINT ["/app/{file}", "-jar", "/app/app.jar"]); log caught exceptions with the Throwable: log.error("message", e)`,
		Executable: true,
		template:   "snippets/java/otel-java.sh.tmpl",
	},
	{
		Name:     "node",
		Path:     "instrumentation.js",
		Install:  "npm i @opentelemetry/sdk-node @opentelemetry/auto-instrumentations-node @opentelemetry/resources",
		Use:      "node --require ./{file} app.js (log through pino: logger.error({ err }, 'message'))",
		template: "snippets/node/instrumentation.js.tmpl",
	},
	{
		Name:     "python",
		Path:     "observability.py",
		Install:  "pip install opentelemetry-sdk opentelemetry-exporter-otlp-proto-http opentelemetry-instrumentation-logging",
		Use:      "call setup_observability() from observability.py once at startup; log failures with logger.exception(...)",
		template: "snippets/python/observability.py.tmpl",
	},
	{
		Name:     "ruby",
		Path:     "observability.rb",
		Install:  "gem install opentelemetry-sdk opentelemetry-exporter-otlp opentelemetry-logs-sdk opentelemetry-exporter-otlp-logs opentelemetry-instrumentation-logger (or the same gems in the Gemfile)",
		Use:      "require it once at boot; report a caught exception with Observability.record_exception(e, 'message')",
		template: "snippets/ruby/observability.rb.tmpl",
	},
	{
		Name:     "swift",
		Path:     "Telemetry.swift",
		Install:  "Swift packages (Xcode 16.3+, Swift 6.1: 2.6.0 pulls grpc-swift 1.27.6, whose manifest needs it): OpenTelemetryApi and OpenTelemetrySdk from github.com/open-telemetry/opentelemetry-swift-core, OpenTelemetryProtocolExporterHTTP from github.com/open-telemetry/opentelemetry-swift (2.6.0; add ResourceExtension too for device and OS attributes)",
		Use:      `add {file} to the app target; call Telemetry.start() first at launch and Telemetry.flush() when the app goes to the background; report caught errors with AppLog.error("message", error, group: "area.failure")`,
		Then:     "set DEPLOYMENT_ENVIRONMENT to the env name and OTEL_EXPORTER_OTLP_ENDPOINT in Info.plist: on Reliant Cloud to the endpoint `forge obs client-key <env> <app>` prints (a publishable app key, forge.ClientApp), else to your relay, an OpenTelemetry Collector you run that holds the ingest token; the token never ships in an app (forge skill load observability/instrument)",
		template: "snippets/swift/Telemetry.swift.tmpl",
	},
}

// aliases are other names a --lang value goes by, and what the OpenTelemetry
// SDKs report as telemetry.sdk.language.
var aliases = map[string]string{
	"nodejs":        "node",
	"jvm":           "java",
	"ios":           "swift",
	"supabase-edge": "deno",
	"deno-rust":     "deno", // Deno's built-in OpenTelemetry (OTEL_DENO=true)
}

// Canonical is name trimmed and lowercased, its alias resolved: what Get and
// Unsupported take.
func Canonical(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if to, ok := aliases[name]; ok {
		return to
	}
	return name
}

// Languages are the --lang values with a snippet, sorted.
func Languages() []string {
	out := make([]string, len(langs))
	for i, l := range langs {
		out[i] = l.Name
	}
	sort.Strings(out)
	return out
}

// Get returns the snippet for name.
func Get(name string) (Lang, bool) {
	for _, l := range langs {
		if l.Name == name {
			return l, true
		}
	}
	return Lang{}, false
}

// Unsupported says why name, a language the instrument skills cover, has no
// snippet of its own here.
func Unsupported(name string) (string, bool) {
	switch name {
	case "kotlin":
		// Not an alias: a Kotlin repo is as often a Ktor or Spring service as an
		// Android app, and the two bootstraps share nothing.
		return "Kotlin runs in two places: use --lang android for an Android app, --lang java for a JVM service (the Java agent instruments Kotlin, Ktor and Spring)", true
	}
	return "", false
}

var serviceRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// ValidService reports whether s may be rendered into a source file as a
// service.name: it lands inside string literals in every language, so only a
// conservative set of characters is accepted.
func ValidService(s string) bool { return serviceRE.MatchString(s) }

// Render is the snippet's source with service as the service.name it falls
// back to when OTEL_SERVICE_NAME is unset.
func (l Lang) Render(service string) ([]byte, error) {
	if !ValidService(service) {
		return nil, fmt.Errorf("service name %q: use letters, digits, '.', '_' and '-', starting with a letter or digit", service)
	}
	raw, err := snippets.ReadFile(l.template)
	if err != nil {
		return nil, err
	}
	return []byte(strings.ReplaceAll(string(raw), servicePlaceholder, service)), nil
}

// PathIn is where --write puts the file for a project rooted at dir: Ruby's
// goes in config/initializers of a Rails app, a Node package with "type":
// "module" gets a .cjs file, since the snippet is CommonJS (--require cannot
// load it as an ES module), Android's goes in the app module's sources, a
// Swift package's in its only target, and Deno's in supabase/functions/_shared
// when the functions are Supabase's.
func (l Lang) PathIn(dir string) string {
	switch l.Name {
	case "ruby":
		if exists(dir, "config", "application.rb") {
			return filepath.Join("config", "initializers", "observability.rb")
		}
	case "node":
		if raw, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil && esmPackage(raw) {
			return "instrumentation.cjs"
		}
	case "android":
		for _, module := range []string{"app", ""} {
			if exists(dir, module, "src", "main") {
				return filepath.Join(module, "src", "main", "java", "observability", l.Path)
			}
		}
	case "swift":
		if exists(dir, "Package.swift") {
			if targets := subdirs(filepath.Join(dir, "Sources")); len(targets) == 1 {
				return filepath.Join("Sources", targets[0], l.Path)
			}
		}
	case "deno":
		if exists(dir, "supabase", "functions") {
			return filepath.Join("supabase", "functions", "_shared", l.Path)
		}
	}
	return filepath.FromSlash(l.Path)
}

func exists(dir string, elem ...string) bool {
	_, err := os.Stat(filepath.Join(append([]string{dir}, elem...)...))
	return err == nil
}

func subdirs(dir string) []string {
	entries, _ := os.ReadDir(dir)
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

func esmPackage(packageJSON []byte) bool {
	var p struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(packageJSON, &p) == nil && p.Type == "module"
}

// UseFor is Use for the file written at path.
func (l Lang) UseFor(path string) string {
	return strings.ReplaceAll(l.Use, "{file}", filepath.Base(path))
}

// markers are the files that name a project's language, by language. A
// marker is a file or directory relative to the project root, or a glob.
var markers = []struct {
	lang  string
	files []string
	globs []string
}{
	{"go", []string{"go.mod"}, nil},
	{"node", []string{"package.json"}, nil},
	{"python", []string{"pyproject.toml", "requirements.txt", "setup.py", "Pipfile"}, nil},
	{"ruby", []string{"Gemfile"}, nil},
	{"dotnet", nil, []string{"*.csproj", "*.fsproj", "*.sln"}},
	{"java", []string{"pom.xml", "build.gradle", "build.gradle.kts"}, nil},
	{"android", []string{"app/src/main/AndroidManifest.xml", "src/main/AndroidManifest.xml"}, nil},
	{"swift", []string{"Package.swift"}, []string{"*.xcodeproj", "*.xcworkspace"}},
	{"deno", []string{"deno.json", "deno.jsonc", "supabase/functions"}, nil},
}

// androidGradle reports whether the Gradle build in dir applies the Android
// plugin, for a project whose manifest is not where markers look: by plugin
// id in the root or app build script, or in the version catalog that a
// `alias(libs.plugins.android.application)` resolves through.
func androidGradle(dir string) bool {
	for _, f := range []string{"build.gradle", "build.gradle.kts", "app/build.gradle", "app/build.gradle.kts", "gradle/libs.versions.toml"} {
		if raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f))); err == nil && strings.Contains(string(raw), "com.android.") {
			return true
		}
	}
	return false
}

// Detect names the language of the project in dir from its manifests: ("", nil)
// when none is there, an error naming every candidate when several are (a
// monorepo root), so a caller never guesses. An Android app is a Gradle
// build too; it is android, not java.
func Detect(dir string) (string, error) {
	var found []string
	for _, m := range markers {
		hit := m.lang == "android" && androidGradle(dir)
		for _, f := range m.files {
			if exists(dir, filepath.FromSlash(f)) {
				hit = true
			}
		}
		for _, g := range m.globs {
			if matches, _ := filepath.Glob(filepath.Join(dir, g)); len(matches) > 0 {
				hit = true
			}
		}
		if hit {
			found = append(found, m.lang)
		}
	}
	if slices.Contains(found, "android") {
		found = slices.DeleteFunc(found, func(l string) bool { return l == "java" })
	}
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("%s: more than one language's manifest is here (%s)", dir, strings.Join(found, ", "))
}
