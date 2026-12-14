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
// records it sent inspected; a language nobody ran is not shipped (Java and
// Deno: see Unsupported).
package obssnippet

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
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
	// Name is the --lang value: python, node, go, ruby or dotnet.
	Name string
	// Path is where --write puts the file, relative to the directory it runs
	// in; use PathIn for the one that depends on the project's layout.
	Path string
	// Install is what the file's imports need.
	Install string
	// Use is how the app loads it; {file} is the written file's name.
	Use string

	template string
}

var langs = []Lang{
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

// Unsupported says why name, a language the monitoring-only skill covers, has
// no snippet here.
func Unsupported(name string) (string, bool) {
	switch name {
	case "java":
		return "Java needs no bootstrap file: the OpenTelemetry Java agent (-javaagent:opentelemetry-javaagent.jar) instruments the app and its log framework without code", true
	case "deno":
		return "Deno has no generated snippet yet", true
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
// goes in config/initializers of a Rails app, and a Node package with
// "type": "module" gets a .cjs file, since the snippet is CommonJS (--require
// cannot load it as an ES module).
func (l Lang) PathIn(dir string) string {
	switch l.Name {
	case "ruby":
		if _, err := os.Stat(filepath.Join(dir, "config", "application.rb")); err == nil {
			return filepath.Join("config", "initializers", "observability.rb")
		}
	case "node":
		if raw, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil && esmPackage(raw) {
			return "instrumentation.cjs"
		}
	}
	return filepath.FromSlash(l.Path)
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

// markers are the files that name a project's language, by language.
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
	{"deno", []string{"deno.json", "deno.jsonc"}, nil},
}

// Detect names the language of the project in dir from its manifests: ("", nil)
// when none is there, an error naming every candidate when several are (a
// monorepo root), so a caller never guesses.
func Detect(dir string) (string, error) {
	var found []string
	for _, m := range markers {
		hit := false
		for _, f := range m.files {
			if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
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
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("%s: more than one language's manifest is here (%s)", dir, strings.Join(found, ", "))
}
