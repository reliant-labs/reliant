package codemod

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/generator"
	"github.com/reliant-labs/forge/internal/templates"
	nativecomponents "github.com/reliant-labs/forge/pkg/components/native"
)

// The fixtures under testdata/mobile are the files forge wrote through v1.34.0,
// one per distinct historic blob, extracted from the release tags. Each fix's
// sha256 table must name exactly them: a table entry with no fixture is a hash
// nobody can reproduce, and a fixture the table lacks is an old render the fix
// would not recognise.

func mobileFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "mobile", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// fixturesIn lists the fixtures of one frozen file (testdata/mobile/<file>/*).
func fixturesIn(t *testing.T, file string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join("testdata", "mobile", file))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		out[e.Name()] = mobileFixture(t, filepath.Join(file, e.Name()))
	}
	if len(out) == 0 {
		t.Fatalf("no fixtures for %s", file)
	}
	return out
}

func TestMobileOldRenderTablesAreExactlyTheFrozenFixtures(t *testing.T) {
	t.Parallel()
	cases := map[string]oldRenders{
		"route.ts":                   nextDevLogOld,
		"devlog-plugin.ts":           viteDevLogOld,
		"metro.config.js":            metroOld,
		"input.tsx":                  nativeInputOld,
		"query-client.ts":            sharedHelpers[0].old,
		"use-api-query.ts":           sharedHelpers[1].old,
		"use-api-mutation.ts":        sharedHelpers[2].old,
		"use-join.ts":                sharedHelpers[3].old,
		"use-query-resource.ts":      sharedHelpers[4].old,
		"use-optimistic-mutation.ts": sharedHelpers[5].old,
		"ws-transport.ts":            workspaceHooks[0].old,
		"ws-use-api-query.ts":        workspaceHooks[1].old,
		"ws-use-api-mutation.ts":     workspaceHooks[2].old,
		"ws-tsconfig.json":           workspaceHooks[3].old,
	}
	for file, table := range cases {
		got := map[string]bool{}
		for _, body := range fixturesIn(t, file) {
			got[sha256Hex([]byte(body))] = true
		}
		for sum := range table {
			if !got[sum] {
				t.Errorf("%s: the table names %s, which no frozen fixture hashes to", file, sum)
			}
		}
		for sum := range got {
			if _, ok := table[sum]; !ok {
				t.Errorf("%s: a frozen fixture hashes to %s, which the table does not recognise", file, sum)
			}
		}
	}
}

func projectWithFrontend(t *testing.T, kind, name string) string {
	t.Helper()
	dir := t.TempDir()
	tfWrite(t, dir, "go.mod", "module example.com/fx\n\ngo 1.24\n")
	marker := map[string]string{"nextjs": "next.config.ts", "vite-spa": "vite.config.ts", "react-native": "app.json"}[kind]
	tfWrite(t, dir, "frontends/"+name+"/"+marker, "{}\n")
	return dir
}

// expectNoRewrite requires a run that rewrote nothing, and returns its Next notes.
func expectNoRewrite(t *testing.T, dir, name string) []string {
	t.Helper()
	rep := runFix(t, dir, name, true)
	if rep.Changed() {
		t.Fatalf("%s rewrote a file it should have left alone: %+v", name, rep)
	}
	return rep.Next
}

// ---- dev-log forged lines ----------------------------------------------------

func TestTemplateFix_DevLogForgedLines(t *testing.T) {
	t.Parallel()
	cases := []struct {
		kind, name, rel, tpl, fixture string
	}{
		{"nextjs", "web", nextDevLogRel, nextDevLogTpl, "route.ts"},
		{"vite-spa", "app", viteDevLogRel, viteDevLogTpl, "devlog-plugin.ts"},
	}
	for _, c := range cases {
		current, err := templates.FrontendTemplates().Get(c.tpl)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(current), "function sanitize") || strings.Contains(string(current), devLogForgedLine) {
			t.Fatalf("%s: the template must carry the fix: sanitize() and a per-line prefix", c.tpl)
		}
		for blob, old := range fixturesIn(t, c.fixture) {
			t.Run(c.kind+"/"+blob, func(t *testing.T) {
				t.Parallel()
				dir := projectWithFrontend(t, c.kind, c.name)
				rel := "frontends/" + c.name + "/" + c.rel
				tfWrite(t, dir, rel, old)
				dry := runFix(t, dir, "dev-log-forged-lines", false)
				if !dry.Changed() || tfRead(t, dir, rel) != old {
					t.Fatalf("a dry run must plan the rewrite and write nothing, got %+v", dry)
				}
				rep := runFix(t, dir, "dev-log-forged-lines", true)
				if len(rep.Rewrites) != 1 || !strings.HasPrefix(rep.Rewrites[0], rel+": ") {
					t.Fatalf("want one rewrite of %s, got %+v", rel, rep)
				}
				if got := tfRead(t, dir, rel); got != string(current) {
					t.Fatalf("the rewrite is not the template: %s", firstDiff(got, string(current)))
				}
				if again := runFix(t, dir, "dev-log-forged-lines", true); again.Changed() || len(again.Next) > 0 {
					t.Fatalf("a second run must be a no-op, got %+v", again)
				}
			})
		}
	}
}

func TestTemplateFix_DevLogForgedLines_LeavesAnEditedReceiverAlone(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ kind, name, rel, fixture, blob string }{
		{"nextjs", "web", nextDevLogRel, "route.ts", "fc60d6f9"},
		{"vite-spa", "app", viteDevLogRel, "devlog-plugin.ts", "d2bc4acf"},
	} {
		t.Run(c.kind, func(t *testing.T) {
			t.Parallel()
			dir := projectWithFrontend(t, c.kind, c.name)
			rel := "frontends/" + c.name + "/" + c.rel
			edited := mobileFixture(t, c.fixture+"/"+c.blob) + "// our own addition\n"
			tfWrite(t, dir, rel, edited)
			next := expectNoRewrite(t, dir, "dev-log-forged-lines")
			if tfRead(t, dir, rel) != edited {
				t.Fatal("an edited receiver was rewritten")
			}
			if len(next) != 1 || !strings.HasPrefix(next[0], rel+": ") || !strings.Contains(next[0], "forge a '[up]'") {
				t.Fatalf("an edited receiver that still forges lines must say what to change, got %q", next)
			}
			// An edited receiver that already prefixes every line is no one's business.
			tfWrite(t, dir, rel, "export function formatEntry() {\n  return line.split(\"\\n\").map((l) => `[browser:${level}] ${l}`).join(\"\\n\");\n}\n")
			if next := expectNoRewrite(t, dir, "dev-log-forged-lines"); len(next) != 0 {
				t.Fatalf("a receiver that already prefixes every line was flagged: %q", next)
			}
		})
	}
}

func TestTemplateFix_DevLogForgedLines_LeavesAFrontendWithoutAReceiverAlone(t *testing.T) {
	t.Parallel()
	dir := projectWithFrontend(t, "react-native", "mobile")
	if next := expectNoRewrite(t, dir, "dev-log-forged-lines"); len(next) != 0 {
		t.Fatalf("an Expo frontend has no receiver file to fix: %q", next)
	}
}

// ---- portable runtime imports ------------------------------------------------

func TestTemplateFix_PortableRuntimeImports(t *testing.T) {
	t.Parallel()
	for _, h := range sharedHelpers {
		current, err := templates.FrontendTemplates().Get(h.tmpl)
		if err != nil {
			t.Fatal(err)
		}
		if rootBarrelImport.Match(current) {
			t.Fatalf("%s: the template still imports the root barrel", h.tmpl)
		}
		file := strings.TrimSuffix(filepath.Base(h.rel), ".ts") + ".ts"
		for blob, old := range fixturesIn(t, file) {
			t.Run(file+"/"+blob, func(t *testing.T) {
				t.Parallel()
				dir := projectWithFrontend(t, "react-native", "mobile")
				rel := "frontends/mobile/" + h.rel
				tfWrite(t, dir, rel, old)
				assertConvergesIn(t, dir, "native-portable-runtime-imports", rel, old, string(current))
			})
		}
	}
	t.Run("a web frontend is left alone", func(t *testing.T) {
		t.Parallel()
		dir := projectWithFrontend(t, "nextjs", "web")
		old := mobileFixture(t, "use-api-query.ts/07556760")
		tfWrite(t, dir, "frontends/web/src/hooks/use-api-query.ts", old)
		if next := expectNoRewrite(t, dir, "native-portable-runtime-imports"); len(next) != 0 {
			t.Fatalf("web frontends gain nothing from this fix: %q", next)
		}
		if tfRead(t, dir, "frontends/web/src/hooks/use-api-query.ts") != old {
			t.Fatal("a web frontend's hook was rewritten")
		}
	})
	t.Run("an edited helper that imports the barrel says what to change", func(t *testing.T) {
		t.Parallel()
		dir := projectWithFrontend(t, "react-native", "mobile")
		rel := "frontends/mobile/src/lib/query-client.ts"
		edited := mobileFixture(t, "query-client.ts/9cbfc0dc") + "\nexport const mine = 1;\n"
		tfWrite(t, dir, rel, edited)
		next := expectNoRewrite(t, dir, "native-portable-runtime-imports")
		if tfRead(t, dir, rel) != edited || len(next) != 1 || !strings.Contains(next[0], "/interceptors") {
			t.Fatalf("want a Next note naming /interceptors and no rewrite, got %q", next)
		}
	})
}

// assertConvergesIn is assertConverges for a project directory the caller built.
func assertConvergesIn(t *testing.T, dir, name, rel, old, want string) {
	t.Helper()
	dry := runFix(t, dir, name, false)
	if !dry.Changed() || tfRead(t, dir, rel) != old {
		t.Fatalf("dry run: want a planned rewrite and no write, got %+v", dry)
	}
	rep := runFix(t, dir, name, true)
	if len(rep.Rewrites) != 1 || !strings.HasPrefix(rep.Rewrites[0], rel+": ") {
		t.Fatalf("want one rewrite of %s, got %+v", rel, rep)
	}
	if got := tfRead(t, dir, rel); got != want {
		t.Fatalf("the rewrite is not the template: %s", firstDiff(got, want))
	}
	if again := runFix(t, dir, name, true); again.Changed() || len(again.Next) > 0 {
		t.Fatalf("a second run must be a no-op, got %+v", again)
	}
}

// ---- workspace hooks ---------------------------------------------------------

func TestTemplateFix_WorkspaceHooks(t *testing.T) {
	t.Parallel()
	starter := generator.WorkspaceHooksStarter()
	for _, c := range []struct{ file, rel string }{
		{"ws-transport.ts", "src/transport.ts"},
		{"ws-tsconfig.json", "tsconfig.json"},
	} {
		t.Run(c.rel, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			tfWrite(t, dir, "go.mod", "module example.com/fx\n\ngo 1.24\n")
			rel := "packages/hooks/" + c.rel
			old := mobileFixture(t, c.file+"/b457eade0")
			tfWrite(t, dir, rel, old)
			assertConvergesIn(t, dir, "workspace-hooks-lazy-transport", rel, old, starter[c.rel])
		})
	}
	t.Run("the other hooks take the portable import", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct{ file, rel string }{
			{"ws-use-api-query.ts", "src/use-api-query.ts"},
			{"ws-use-api-mutation.ts", "src/use-api-mutation.ts"},
		} {
			dir := t.TempDir()
			tfWrite(t, dir, "go.mod", "module example.com/fx\n\ngo 1.24\n")
			tfWrite(t, dir, "packages/hooks/package.json", "{}\n")
			rel := "packages/hooks/" + c.rel
			old := mobileFixture(t, c.file+"/b457eade0")
			tfWrite(t, dir, rel, old)
			assertConvergesIn(t, dir, "native-portable-runtime-imports", rel, old, starter[c.rel])
		}
	})
	t.Run("an edited transport that still resolves at import says what to change", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		tfWrite(t, dir, "go.mod", "module example.com/fx\n\ngo 1.24\n")
		rel := "packages/hooks/src/transport.ts"
		edited := mobileFixture(t, "ws-transport.ts/b457eade0") + "\n// our own instrumentation\n"
		tfWrite(t, dir, rel, edited)
		next := expectNoRewrite(t, dir, "workspace-hooks-lazy-transport")
		if tfRead(t, dir, rel) != edited || len(next) != 1 || !strings.Contains(next[0], "forwarding transport") {
			t.Fatalf("want a Next note and no rewrite, got %q", next)
		}
	})
	t.Run("a project without the package is untouched", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		tfWrite(t, dir, "go.mod", "module example.com/fx\n\ngo 1.24\n")
		if next := expectNoRewrite(t, dir, "workspace-hooks-lazy-transport"); len(next) != 0 {
			t.Fatalf("got %q", next)
		}
	})
}

// ---- native Input --------------------------------------------------------------

func TestTemplateFix_NativeInputRef(t *testing.T) {
	t.Parallel()
	current, err := nativecomponents.NewLibrary().Get("input")
	if err != nil {
		t.Fatal(err)
	}
	old := mobileFixture(t, "input.tsx/bc04f201")
	dir := t.TempDir()
	tfWrite(t, dir, "go.mod", "module example.com/fx\n\ngo 1.24\n")
	rel := "packages/ui-native/src/components/input.tsx"
	tfWrite(t, dir, rel, old)
	assertConvergesIn(t, dir, "native-input-ref", rel, old, current)

	edited := old + "\n// ours\n"
	tfWrite(t, dir, rel, edited)
	next := expectNoRewrite(t, dir, "native-input-ref")
	if tfRead(t, dir, rel) != edited || len(next) != 1 || !strings.Contains(next[0], "React.ComponentRef") {
		t.Fatalf("an edited Input must be left alone with a note, got %q", next)
	}
}

// ---- metro.config.js ---------------------------------------------------------

func TestTemplateFix_NativeMetroConfig(t *testing.T) {
	t.Parallel()
	current, err := templates.FrontendTemplates().Get("react-native/metro.config.js")
	if err != nil {
		t.Fatal(err)
	}
	old := mobileFixture(t, "metro.config.js/fb14298e")
	pkg := func(expo string) string {
		b, _ := json.Marshal(map[string]any{"dependencies": map[string]string{"expo": expo}})
		return string(b)
	}
	t.Run("on SDK 58 the unedited file is replaced", func(t *testing.T) {
		t.Parallel()
		dir := projectWithFrontend(t, "react-native", "mobile")
		tfWrite(t, dir, "frontends/mobile/package.json", pkg("58.1.4"))
		rel := "frontends/mobile/metro.config.js"
		tfWrite(t, dir, rel, old)
		assertConvergesIn(t, dir, "native-metro-config", rel, old, string(current))
	})
	t.Run("on SDK 52 nothing is rewritten and the playbook is named", func(t *testing.T) {
		t.Parallel()
		dir := projectWithFrontend(t, "react-native", "mobile")
		tfWrite(t, dir, "frontends/mobile/package.json", pkg("~52.0.0"))
		rel := "frontends/mobile/metro.config.js"
		tfWrite(t, dir, rel, old)
		next := expectNoRewrite(t, dir, "native-metro-config")
		if tfRead(t, dir, rel) != old || len(next) != 1 || !strings.Contains(next[0], "native-dev-loop") || !strings.Contains(next[0], "native-sdk") {
			t.Fatalf("want a Next note naming the playbook and no rewrite, got %q", next)
		}
	})
	t.Run("an edited file without the resolver is listed", func(t *testing.T) {
		t.Parallel()
		dir := projectWithFrontend(t, "react-native", "mobile")
		tfWrite(t, dir, "frontends/mobile/package.json", pkg("58.1.4"))
		rel := "frontends/mobile/metro.config.js"
		edited := old + "\n// ours\n"
		tfWrite(t, dir, rel, edited)
		next := expectNoRewrite(t, dir, "native-metro-config")
		if tfRead(t, dir, rel) != edited || len(next) != 1 {
			t.Fatalf("want one Next note and no rewrite, got %q", next)
		}
	})
	t.Run("an edited file that has the resolver is no one's business", func(t *testing.T) {
		t.Parallel()
		dir := projectWithFrontend(t, "react-native", "mobile")
		tfWrite(t, dir, "frontends/mobile/package.json", pkg("58.1.4"))
		tfWrite(t, dir, "frontends/mobile/metro.config.js", "config.resolver.resolveRequest = () => {};\n")
		if next := expectNoRewrite(t, dir, "native-metro-config"); len(next) != 0 {
			t.Fatalf("got %q", next)
		}
	})
}

// ---- Expo SDK: advise only -------------------------------------------------------

func TestTemplateFix_ExpoSDKIsAdviseOnly(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		expo     string
		wantNext bool
	}{{"~52.0.0", true}, {"57.0.1", true}, {"58.1.4", false}, {"~58.0.0", false}, {"", false}} {
		t.Run(tc.expo, func(t *testing.T) {
			t.Parallel()
			dir := projectWithFrontend(t, "react-native", "mobile")
			body := `{"name":"mobile","dependencies":{"expo":"` + tc.expo + `"}}`
			tfWrite(t, dir, "frontends/mobile/package.json", body)
			next := expectNoRewrite(t, dir, "native-expo-sdk-58")
			if tfRead(t, dir, "frontends/mobile/package.json") != body {
				t.Fatal("package.json was rewritten: the SDK upgrade is Expo's")
			}
			if (len(next) == 1) != tc.wantNext || (len(next) > 1) || (tc.wantNext && !strings.Contains(next[0], "native-sdk")) {
				t.Fatalf("expo %q: Next = %q", tc.expo, next)
			}
		})
	}
}

func TestTemplateFix_ExpoPeerPinsNamesAnAppThatLetsThemFloat(t *testing.T) {
	t.Parallel()
	const pinned = `,"react-native-gesture-handler":"~3.3.0","react-native-reanimated":"4.7.1","react-native-worklets":"0.13.3"`
	for _, tc := range []struct {
		name, deps string
		wantCmd    string
	}{
		{"scaffolded before the pins", `"expo":"58.1.5"`, "npx expo install react-native-gesture-handler react-native-reanimated react-native-worklets"},
		{"one still floating", `"expo":"~58.1.5","react-native-gesture-handler":"~3.3.0","react-native-reanimated":"4.7.1"`, "npx expo install react-native-worklets"},
		{"pinned", `"expo":"58.1.5"` + pinned, ""},
		{"older SDK is the upgrade's job", `"expo":"~52.0.0"`, ""},
		{"not an Expo app", `"react-native":"0.88.2"`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := projectWithFrontend(t, "react-native", "mobile")
			body := `{"name":"mobile","dependencies":{` + tc.deps + `}}`
			tfWrite(t, dir, "frontends/mobile/package.json", body)
			next := expectNoRewrite(t, dir, "native-expo-peer-pins")
			if tfRead(t, dir, "frontends/mobile/package.json") != body {
				t.Fatal("package.json was rewritten: expo install picks the versions")
			}
			if tc.wantCmd == "" {
				if len(next) != 0 {
					t.Fatalf("Next = %q, want none", next)
				}
				return
			}
			if len(next) != 1 || !strings.Contains(next[0], "'"+tc.wantCmd+"'") {
				t.Fatalf("Next = %q, want one note running %q", next, tc.wantCmd)
			}
		})
	}
}

// ---- every fix: ownership --------------------------------------------------------

func TestMobileFixes_LeaveADisownedFileAlone(t *testing.T) {
	t.Parallel()
	dir := projectWithFrontend(t, "nextjs", "web")
	rel := "frontends/web/" + nextDevLogRel
	tfWrite(t, dir, rel, mobileFixture(t, "route.ts/fc60d6f9"))
	cs, err := checksums.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	cs.Disowned[rel] = checksums.DisownedEntry{Reason: "ours"}
	if err := checksums.Save(dir, cs); err != nil {
		t.Fatal(err)
	}
	if next := expectNoRewrite(t, dir, "dev-log-forged-lines"); len(next) != 0 {
		t.Fatalf("a disowned file must be left alone and unmentioned, got %q", next)
	}
}

// Every fix is keyed to the release the foundation ships in, an Upgrade and
// Advise codemod, so `forge project upgrade` runs it on the crossing and
// `forge generate` names a project it has not reached.
func TestMobileFixesAreTemplateFixesKeyedToTheNextRelease(t *testing.T) {
	t.Parallel()
	for _, name := range []string{
		"dev-log-forged-lines", "native-portable-runtime-imports", "workspace-hooks-lazy-transport",
		"native-input-ref", "native-metro-config", "native-expo-sdk-58",
	} {
		c, ok := Lookup(name)
		if !ok {
			t.Errorf("%s is not registered", name)
			continue
		}
		if c.Version != "v1.49.0" || !c.Upgrade || !c.Advise || !c.Scoped {
			t.Errorf("%s: %+v, want an Upgrade+Advise+Scoped template fix keyed to v1.49.0", name, c)
		}
	}
}

// The advise-only SDK fix never writes, even when run to apply.
func TestExpoSDKAdviseNeverRewrites(t *testing.T) {
	t.Parallel()
	dir := projectWithFrontend(t, "react-native", "mobile")
	tfWrite(t, dir, "frontends/mobile/package.json", `{"dependencies":{"expo":"~52.0.0"}}`)
	c, _ := Lookup("native-expo-sdk-58")
	rep, err := c.Run(dir, Options{Write: true})
	if err != nil || rep.Changed() || len(rep.Next) != 1 {
		t.Fatalf("want one note and no rewrite, got %+v, %v", rep, err)
	}
}
