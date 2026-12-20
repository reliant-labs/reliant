package obssnippet

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEveryLanguageRendersTheContract(t *testing.T) {
	for _, name := range Languages() {
		l, ok := Get(name)
		if !ok {
			t.Fatalf("%s listed but not found", name)
		}
		src, err := l.Render("checkout-api")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		s := string(src)
		if strings.Contains(s, servicePlaceholder) || !strings.Contains(s, "checkout-api") {
			t.Errorf("%s: service not rendered", name)
		}
		// A server's version is what CI deployed; an app's is its build.
		version := map[string]string{"android": "versionCode", "swift": "CFBundleVersion"}[name]
		if version == "" {
			version = "GIT_SHA"
		}
		for _, want := range []string{"service.version", "deployment.environment.name", version, "exception.type"} {
			if name == "java" && want == "exception.type" {
				want = "Throwable" // the agent stamps exception.* from the logged Throwable
			}
			if !strings.Contains(s, want) {
				t.Errorf("%s lacks %q", name, want)
			}
		}
	}
}

func TestLanguagesCoverTheInstrumentGuidesThatShipAFile(t *testing.T) {
	want := "android deno dotnet go java node python ruby swift"
	if got := strings.Join(Languages(), " "); got != want {
		t.Errorf("Languages() = %s, want %s", got, want)
	}
}

func TestCanonicalResolvesAliasesAndKotlinIsRefused(t *testing.T) {
	for in, want := range map[string]string{"nodejs": "node", " iOS ": "swift", "JVM": "java", "supabase-edge": "deno", "go": "go"} {
		if got := Canonical(in); got != want {
			t.Errorf("Canonical(%q) = %q, want %q", in, got, want)
		}
	}
	why, ok := Unsupported("kotlin")
	if !ok || !strings.Contains(why, "--lang android") || !strings.Contains(why, "--lang java") {
		t.Errorf("Unsupported(kotlin) = %q, %v: it must name both runtimes", why, ok)
	}
	for _, l := range Languages() {
		if _, ok := Unsupported(l); ok {
			t.Errorf("%s ships a snippet and is also Unsupported", l)
		}
	}
}

func TestOnlyTheJavaLauncherIsExecutable(t *testing.T) {
	for _, name := range Languages() {
		l, _ := Get(name)
		if l.Executable != (name == "java") {
			t.Errorf("%s: Executable = %v", name, l.Executable)
		}
		src, _ := l.Render("x")
		if l.Executable && !strings.HasPrefix(string(src), "#!/bin/sh\n") {
			t.Errorf("%s is executable but has no #!/bin/sh line", name)
		}
	}
}

func TestGoSnippetParses(t *testing.T) {
	l, _ := Get("go")
	src, err := l.Render("x")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "observability.go", src, parser.AllErrors); err != nil {
		t.Fatal(err)
	}
}

func TestRenderRefusesAServiceNameThatCouldBreakOutOfAStringLiteral(t *testing.T) {
	l, _ := Get("python")
	for _, bad := range []string{`a"b`, "a b", "", "$(x)", "a\nb"} {
		if _, err := l.Render(bad); err == nil {
			t.Errorf("Render(%q) accepted", bad)
		}
	}
}

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for f, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(f))
		if strings.HasSuffix(f, "/") {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDetect(t *testing.T) {
	for name, c := range map[string]struct {
		files map[string]string // a name ending in / is a directory
		want  string
		err   bool
	}{
		"none":     {nil, "", false},
		"go":       {map[string]string{"go.mod": ""}, "go", false},
		"csproj":   {map[string]string{"App.csproj": ""}, "dotnet", false},
		"monorepo": {map[string]string{"go.mod": "", "package.json": ""}, "", true},

		"maven":         {map[string]string{"pom.xml": "<project/>"}, "java", false},
		"kotlin jvm":    {map[string]string{"build.gradle.kts": `plugins { kotlin("jvm") version "2.2.0" }`}, "java", false},
		"spring gradle": {map[string]string{"settings.gradle": "", "build.gradle": "plugins { id 'org.springframework.boot' }"}, "java", false},
		// An Android app is a Gradle build too: android, never java.
		"android root plugin":    {map[string]string{"build.gradle.kts": `plugins { id("com.android.application") version "9.0.0" apply false }`, "app/build.gradle.kts": ""}, "android", false},
		"android app module":     {map[string]string{"build.gradle": "", "app/build.gradle": "plugins { id 'com.android.application' }"}, "android", false},
		"android catalog":        {map[string]string{"build.gradle.kts": "plugins { alias(libs.plugins.android.application) apply false }", "gradle/libs.versions.toml": `android-application = { id = "com.android.application", version.ref = "agp" }`}, "android", false},
		"android manifest":       {map[string]string{"build.gradle": "", "app/src/main/AndroidManifest.xml": "<manifest/>"}, "android", false},
		"swift package":          {map[string]string{"Package.swift": ""}, "swift", false},
		"xcode project":          {map[string]string{"Shop.xcodeproj/": ""}, "swift", false},
		"xcode workspace":        {map[string]string{"Shop.xcworkspace/": ""}, "swift", false},
		"deno":                   {map[string]string{"deno.jsonc": "{}"}, "deno", false},
		"supabase functions":     {map[string]string{"supabase/functions/orders/index.ts": ""}, "deno", false},
		"supabase, no functions": {map[string]string{"supabase/config.toml": ""}, "", false},
		// An iOS app beside its Supabase backend, or a Next.js app beside
		// Supabase functions: two runtimes, so the caller is asked.
		"ios and supabase":  {map[string]string{"Shop.xcodeproj/": "", "supabase/functions/": ""}, "", true},
		"node and supabase": {map[string]string{"package.json": "{}", "supabase/functions/": ""}, "", true},
	} {
		dir := t.TempDir()
		writeTree(t, dir, c.files)
		got, err := Detect(dir)
		if got != c.want || (err != nil) != c.err {
			t.Errorf("%s: Detect = %q, %v", name, got, err)
		}
	}
}

func TestPathIn(t *testing.T) {
	for name, c := range map[string]struct {
		lang  string
		files map[string]string
		want  string
	}{
		"android app module":  {"android", map[string]string{"app/src/main/AndroidManifest.xml": ""}, "app/src/main/java/observability/Telemetry.kt"},
		"android module root": {"android", map[string]string{"src/main/AndroidManifest.xml": ""}, "src/main/java/observability/Telemetry.kt"},
		"android elsewhere":   {"android", nil, "Telemetry.kt"},
		"swift one target":    {"swift", map[string]string{"Package.swift": "", "Sources/Shop/main.swift": ""}, "Sources/Shop/Telemetry.swift"},
		"swift two targets":   {"swift", map[string]string{"Package.swift": "", "Sources/A/a.swift": "", "Sources/B/b.swift": ""}, "Telemetry.swift"},
		"xcode project":       {"swift", map[string]string{"Shop.xcodeproj/": ""}, "Telemetry.swift"},
		"supabase functions":  {"deno", map[string]string{"supabase/functions/orders/index.ts": ""}, "supabase/functions/_shared/telemetry.ts"},
		"deno":                {"deno", map[string]string{"deno.json": ""}, "telemetry.ts"},
		"java":                {"java", map[string]string{"pom.xml": ""}, "otel-java.sh"},
	} {
		dir := t.TempDir()
		writeTree(t, dir, c.files)
		l, ok := Get(c.lang)
		if !ok {
			t.Fatalf("%s: no %s snippet", name, c.lang)
		}
		if got := l.PathIn(dir); got != filepath.FromSlash(c.want) {
			t.Errorf("%s: PathIn = %s, want %s", name, got, c.want)
		}
	}
}

// Only Use is rendered with the file's name; a placeholder anywhere else would
// reach the user verbatim.
func TestOnlyUseCarriesTheFilePlaceholder(t *testing.T) {
	for _, name := range Languages() {
		l, _ := Get(name)
		for field, v := range map[string]string{"Install": l.Install, "Then": l.Then, "Path": l.Path} {
			if strings.Contains(v, "{file}") {
				t.Errorf("%s.%s contains {file}, which only Use renders: %s", name, field, v)
			}
		}
	}
}

// opentelemetry-swift 2.6.0 resolves only with Swift 6.1 tools: it pulls
// grpc-swift 1.27.6, whose manifest declares swift-tools 6.1. "Xcode 16+"
// sent Xcode 16.0-16.2 users into "incompatible tools version" (reproduced
// with the Swift 6.0.3 toolchain; 6.1.2 builds and exports).
func TestSwiftInstallNamesTheToolchainItNeeds(t *testing.T) {
	swift, ok := Get("swift")
	if !ok {
		t.Fatal("no swift snippet")
	}
	if !strings.Contains(swift.Install, "Xcode 16.3+") || !strings.Contains(swift.Install, "Swift 6.1") {
		t.Errorf("swift Install = %q, want it to name Xcode 16.3+ / Swift 6.1", swift.Install)
	}
}

// Run on an emulator, the android bootstrap failed twice before any telemetry
// left the app: BuildConfig fields need buildFeatures.buildConfig on AGP 8+,
// and Android refused the export to an http dev relay ("CLEARTEXT
// communication to 10.0.2.2 not permitted by network security policy").
func TestAndroidThenNamesTheBuildConfigSwitchAndCleartext(t *testing.T) {
	l, _ := Get("android")
	for _, want := range []string{"buildConfig = true", "network security config", "cleartext"} {
		if !strings.Contains(l.Then, want) {
			t.Errorf("android Then lacks %q: %s", want, l.Then)
		}
	}
}
