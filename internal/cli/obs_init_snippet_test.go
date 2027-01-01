package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/exitcode"
)

// runInitSplit runs `forge obs init args…` in dir like runInit, with stdout and
// stderr apart (the snippet goes to stdout, so it can be redirected to a file)
// and a control plane that fails the test if anything reaches it.
func runInitSplit(t *testing.T, dir string, cp *fakeCloudCaller, args ...string) (stdout, stderr string, calls int, err error) {
	t.Helper()
	t.Chdir(dir)
	t.Setenv(cloud.ConsoleURLEnv, "")
	var out, errb bytes.Buffer
	prev := obsInitDepsOverride
	t.Cleanup(func() { obsInitDepsOverride = prev })
	connected := 0
	obsInitDepsOverride = &obsInitDeps{
		Connect: func(_ context.Context, controlPlane, _, _ string, _ bool) (obsSession, error) {
			connected++
			return obsSession{Caller: cp, OrgID: "org-1", ControlPlane: controlPlane}, nil
		},
		Getwd:   func() (string, error) { return dir, nil },
		Confirm: noTTY,
		Stdout:  &out,
		Stderr:  &errb,
	}
	cmd := newTestRootCmd(t)
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(append([]string{"obs", "init"}, args...))
	err = cmd.ExecuteContext(context.Background())
	return out.String(), errb.String(), connected + len(cp.calls), err
}

// --lang alone prints the file on stdout and registers nothing: no sign-in, no
// control-plane call, no token.
func TestObsInitLangPrintsTheSnippetOffline(t *testing.T) {
	dir := t.TempDir()
	stdout, stderr, calls, err := runInitSplit(t, dir, fakeInitControlPlane(), "--lang", "python", "--service", "checkout-api")
	if err != nil {
		t.Fatalf("obs init --lang python: %v\n%s", err, stderr)
	}
	if calls != 0 {
		t.Errorf("a bare --lang reached the control plane (%d calls): it must register and mint nothing", calls)
	}
	for _, want := range []string{
		`os.getenv("OTEL_SERVICE_NAME") or "checkout-api"`, // service.name
		`"service.version"`, "GIT_SHA", `"deployment.environment.name"`, // the attribute contract
		"LoggingHandler", "BatchLogRecordProcessor", "OTLPLogExporter", // the logger -> OTLP logs bridge
		`code.function.name`,
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("python snippet lacks %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "@@") {
		t.Errorf("an unrendered placeholder is left in the snippet:\n%s", stdout)
	}
	if !strings.Contains(stderr, "install: pip install opentelemetry-sdk") || strings.Contains(stdout, "  install:") {
		t.Errorf("the install note belongs on stderr, so stdout stays redirectable source:\nstderr=%s", stderr)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("printing wrote %d files into the repo", len(entries))
	}
}

// Every shipped language renders, names the three contract attributes, and
// bridges its logger; a language without a snippet says why.
func TestObsInitLangEveryLanguage(t *testing.T) {
	// Per language: how it bridges logs to OTLP, and where its service.version
	// comes from (a server's from CI, an app's from its build).
	bridge := map[string][]string{
		"python":  {"LoggingHandler", "GIT_SHA", "OTEL_SERVICE_NAME"},
		"node":    {"getNodeAutoInstrumentations", "GIT_SHA", "OTEL_SERVICE_NAME"},
		"go":      {"otelslog", "GIT_SHA", "OTEL_SERVICE_NAME"},
		"ruby":    {"OpenTelemetry::Instrumentation::Logger", "GIT_SHA", "OTEL_SERVICE_NAME"},
		"dotnet":  {"AddOpenTelemetry", "GIT_SHA", "OTEL_SERVICE_NAME"},
		"java":    {"-javaagent:", "CAPTURE_CODE_ATTRIBUTES", "OTEL_SEMCONV_STABILITY_OPT_IN", "GIT_SHA", "OTEL_SERVICE_NAME"},
		"deno":    {"/v1/logs", "/v1/traces", "EdgeRuntime.waitUntil", "traceparent", "GIT_SHA", "OTEL_SERVICE_NAME"},
		"swift":   {"OtlpHttpLogExporter", "OtlpHttpTraceExporter", "CFBundleVersion", "GIT_SHA", "OTEL_EXPORTER_OTLP_ENDPOINT"},
		"android": {"OpenTelemetryRumInitializer", "logsBridge", "versionCode", "relay", `"service.name"`},
	}
	if len(bridge) != 9 {
		t.Fatal("test table drifted from the shipped languages")
	}
	for lang, markers := range bridge {
		t.Run(lang, func(t *testing.T) {
			stdout, _, _, err := runInitSplit(t, t.TempDir(), fakeInitControlPlane(), "--lang", lang)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range append([]string{"service.version", "deployment.environment.name"}, markers...) {
				if !strings.Contains(stdout, want) {
					t.Errorf("%s snippet lacks %q", lang, want)
				}
			}
			if strings.Contains(stdout, "@@") {
				t.Errorf("%s: unrendered placeholder", lang)
			}
		})
	}
	for _, c := range []struct{ lang, why string }{
		{"kotlin", "--lang android for an Android app, --lang java for a JVM service"},
		{"cobol", "use one of android, deno, dotnet, go, java, node, python, ruby, swift"},
	} {
		_, _, _, err := runInitSplit(t, t.TempDir(), fakeInitControlPlane(), "--lang", c.lang)
		if err == nil || exitcode.Of(err) != 1 || !strings.Contains(err.Error(), c.why) {
			t.Errorf("--lang %s: err = %v (exit %d), want exit 1 containing %q", c.lang, err, exitcode.Of(err), c.why)
		}
	}
}

// An app's file sends to a relay, not to the variables `obs init` prints, so
// its notes say so instead of asking for OTEL_* and GIT_SHA.
func TestObsInitLangAppNotesNameTheRelay(t *testing.T) {
	for _, lang := range []string{"swift", "ios", "android"} {
		_, stderr, _, err := runInitSplit(t, t.TempDir(), fakeInitControlPlane(), "--lang", lang)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stderr, "relay") || strings.Contains(stderr, "SERVICE_VERSION (or GIT_SHA)") {
			t.Errorf("--lang %s notes:\n%s", lang, stderr)
		}
	}
}

func TestObsInitWriteWritesAndRefusesToOverwrite(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"go.mod": "module example.com/shop\n\ngo 1.24\n"})
	stdout, _, calls, err := runInitSplit(t, dir, fakeInitControlPlane(), "--lang", "go", "--write", "--service", "shop-api")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Errorf("--write with no env reached the control plane (%d calls)", calls)
	}
	path := filepath.Join(dir, "internal", "observability", "observability.go")
	src := mustRead(t, path)
	if !strings.Contains(src, `"shop-api"`) || !strings.Contains(src, "package observability") {
		t.Errorf("written file is not the rendered Go snippet:\n%s", src)
	}
	if !strings.Contains(stdout, "wrote "+filepath.FromSlash("internal/observability/observability.go")) {
		t.Errorf("stdout = %q", stdout)
	}

	// A second run must not clobber what the author has since edited.
	if err := os.WriteFile(path, []byte("// mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, _, err = runInitSplit(t, dir, fakeInitControlPlane(), "--lang", "go", "--write")
	if err == nil || exitcode.Of(err) != 1 || !strings.Contains(err.Error(), "already exists") || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("overwrite: err = %v (exit %d), want exit 1 naming --force", err, exitcode.Of(err))
	}
	if got := mustRead(t, path); got != "// mine\n" {
		t.Errorf("a refused write changed the file: %q", got)
	}
	if _, _, _, err = runInitSplit(t, dir, fakeInitControlPlane(), "--lang", "go", "--write", "--force"); err != nil {
		t.Fatal(err)
	}
	if got := mustRead(t, path); !strings.Contains(got, "package observability") {
		t.Errorf("--force did not replace the file: %q", got)
	}
}

func TestObsInitWriteDetectsTheLanguage(t *testing.T) {
	for _, c := range []struct {
		name  string
		files map[string]string
		want  string // file written, relative
	}{
		{"go", map[string]string{"go.mod": "module x\n"}, "internal/observability/observability.go"},
		{"node", map[string]string{"package.json": `{"name":"x"}`}, "instrumentation.js"},
		{"node esm", map[string]string{"package.json": `{"type":"module"}`}, "instrumentation.cjs"},
		{"python", map[string]string{"pyproject.toml": "[project]\n"}, "observability.py"},
		{"ruby", map[string]string{"Gemfile": "source 'https://rubygems.org'\n"}, "observability.rb"},
		{"rails", map[string]string{"Gemfile": "x", "config/application.rb": "x"}, "config/initializers/observability.rb"},
		{"dotnet", map[string]string{"App.csproj": "<Project/>"}, "Observability.cs"},
		{"java", map[string]string{"pom.xml": "<project/>"}, "otel-java.sh"},
		{"android", map[string]string{"build.gradle.kts": `plugins { id("com.android.application") apply false }`, "app/src/main/AndroidManifest.xml": "<manifest/>"}, "app/src/main/java/observability/Telemetry.kt"},
		{"swift package", map[string]string{"Package.swift": "// swift-tools-version:6.0\n", "Sources/Shop/main.swift": ""}, "Sources/Shop/Telemetry.swift"},
		{"supabase", map[string]string{"supabase/functions/orders/index.ts": ""}, "supabase/functions/_shared/telemetry.ts"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, c.files)
			if _, _, _, err := runInitSplit(t, dir, fakeInitControlPlane(), "--write"); err != nil {
				t.Fatal(err)
			}
			fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(c.want)))
			if err != nil {
				t.Fatalf("expected %s: %v", c.want, err)
			}
			// The Java launcher is run directly: ./otel-java.sh -jar app.jar.
			if executable := fi.Mode().Perm()&0o111 != 0; runtime.GOOS != "windows" && executable != (c.name == "java") {
				t.Errorf("%s: mode %v", c.want, fi.Mode())
			}
		})
	}

	// Never guess: no manifest, or several, is a refusal that names --lang.
	for name, files := range map[string]map[string]string{
		"none":     {},
		"monorepo": {"go.mod": "module x\n", "package.json": "{}"},
	} {
		dir := t.TempDir()
		writeFiles(t, dir, files)
		_, _, _, err := runInitSplit(t, dir, fakeInitControlPlane(), "--write")
		if err == nil || exitcode.Of(err) != 1 || !strings.Contains(err.Error(), "--lang") {
			t.Errorf("%s: err = %v (exit %d), want exit 1 naming --lang", name, err, exitcode.Of(err))
		}
		if entries, _ := os.ReadDir(dir); len(entries) != len(files) {
			t.Errorf("%s: a refused --write left files behind", name)
		}
	}
}

func TestObsInitForceNeedsWrite(t *testing.T) {
	_, _, _, err := runInitSplit(t, t.TempDir(), fakeInitControlPlane(), "--lang", "go", "--force")
	if err == nil || exitcode.Of(err) != 1 || !strings.Contains(err.Error(), "--write") {
		t.Fatalf("err = %v (exit %d), want exit 1 naming --write", err, exitcode.Of(err))
	}
}

// --service lands in source files as a string literal, so it is validated.
func TestObsInitRefusesAServiceNameThatIsNotALiteralSafeName(t *testing.T) {
	for _, bad := range []string{`a"; os.system("x") #`, "a b", "$(id)", "-lead", ""} {
		if bad == "" {
			continue
		}
		_, _, _, err := runInitSplit(t, t.TempDir(), fakeInitControlPlane(), "--lang", "python", "--service", bad)
		if err == nil || exitcode.Of(err) != 1 {
			t.Errorf("--service %q: err = %v, want exit 1", bad, err)
		}
	}
}

// With an env the registration runs first and the file follows; the same
// document carries both.
func TestObsInitWithEnvRegistersThenWritesTheSnippet(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"forge.yaml": "name: shop\n", "pyproject.toml": "[project]\n"})
	cp := fakeInitControlPlane()
	out, errOut, _, err := runInitSplit(t, dir, cp, "prod", "--write", "--json", "--service", "checkout-api")
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	var doc obsInitDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("not one document: %v\n%s", err, out)
	}
	if len(doc.Envs) != 1 || doc.Envs[0].Token == nil || doc.Envs[0].Token.ID != "jti-1" {
		t.Errorf("the env was not registered: %+v", doc.Envs)
	}
	s := doc.Snippet
	if s == nil || s.Lang != "python" || !s.Detected || !s.Written || s.Path != "observability.py" || !strings.Contains(s.Source, `"checkout-api"`) || s.Install == "" || s.Use == "" {
		t.Fatalf("snippet = %+v", s)
	}
	if got := mustRead(t, filepath.Join(dir, "observability.py")); got != s.Source {
		t.Error("the file on disk is not the document's source")
	}
}

// A refused snippet must not cost a one-time ingest token: it is planned
// before anything is registered or minted.
func TestObsInitBadLangRefusesBeforeMintingAToken(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"forge.yaml": "name: shop\n", "observability.py": "# mine\n"})
	for _, args := range [][]string{
		{"prod", "--lang", "cobol"},
		{"prod", "--lang", "python", "--write"}, // file exists
	} {
		cp := fakeInitControlPlane()
		_, _, calls, err := runInitSplit(t, dir, cp, args...)
		if err == nil || exitcode.Of(err) != 1 {
			t.Fatalf("%v: err = %v, want exit 1", args, err)
		}
		if calls != 0 {
			t.Errorf("%v: reached the control plane (%d calls) before refusing", args, calls)
		}
	}
}
