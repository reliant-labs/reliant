// Copyright (c) 2025 Reliant Labs
package main

import (
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const mod = "github.com/reliant-labs/reliant"

// testGraph is a small module:
//
//	internal/leaf   <- internal/mid  <- cmd/app
//	internal/other                       (no relation)
//	internal/db     embeds db/migrations (not in the dir): DB-backed tests
//	internal/guard  walks every Go file
//	internal/deploy reads deploy/kcl/main.k
//	tools/docgen/cli a docs generator: compiles cmd/app (so mid and leaf),
//	                 internal/fixture (and its embedded data) and gen/reliant/v1
func testGraph() *Graph {
	pkg := func(n string) string { return mod + "/" + n }
	g := &Graph{
		Module:    mod,
		DirPkg:    map[string]string{},
		Files:     map[string]FileInfo{},
		HasEmbed:  map[string]bool{},
		TestDeps:  map[string]map[string]bool{},
		Readers:   map[string][]string{},
		Walkers:   map[string]bool{},
		DBTests:   map[string]bool{},
		BuildDeps: map[string]map[string]bool{},
	}
	for _, n := range []string{"internal/leaf", "internal/mid", "cmd/app", "internal/other", "internal/db", "internal/guard", "internal/deploy", "gen/reliant/v1", "internal/fixture"} {
		g.DirPkg[n] = pkg(n)
		g.Files[n+"/"+path0(n)+".go"] = FileInfo{Pkg: pkg(n), Kind: KindCode}
		g.Files[n+"/"+path0(n)+"_test.go"] = FileInfo{Pkg: pkg(n), Kind: KindTest}
	}
	g.Files["internal/leaf/live_test.go"] = FileInfo{Pkg: pkg("internal/leaf"), Kind: KindIgnored}
	g.Files["internal/fixture/data/x.json"] = FileInfo{Pkg: pkg("internal/fixture"), Kind: KindCode, Embedded: true}
	g.HasEmbed[pkg("internal/fixture")] = true
	dep := func(p string, ds ...string) {
		s := map[string]bool{pkg(p): true}
		for _, d := range ds {
			s[pkg(d)] = true
		}
		g.TestDeps[pkg(p)] = s
	}
	dep("internal/leaf")
	dep("internal/mid", "internal/leaf")
	dep("cmd/app", "internal/mid", "internal/leaf")
	dep("internal/other")
	dep("internal/db")
	dep("internal/guard")
	dep("internal/deploy")
	dep("internal/fixture")
	dep("gen/reliant/v1")
	// A generator has no tests: BuildDeps only, so it selects no Go package.
	g.DirPkg["tools/docgen/cli"] = pkg("tools/docgen/cli")
	g.Files["tools/docgen/cli/main.go"] = FileInfo{Pkg: pkg("tools/docgen/cli"), Kind: KindCode}
	g.BuildDeps[pkg("tools/docgen/cli")] = map[string]bool{}
	for _, d := range []string{"tools/docgen/cli", "cmd/app", "internal/mid", "internal/leaf", "internal/fixture", "gen/reliant/v1"} {
		g.BuildDeps[pkg("tools/docgen/cli")][pkg(d)] = true
	}
	g.DBTests[pkg("internal/db")] = true
	g.Walkers[pkg("internal/guard")] = true
	g.Readers[pkg("internal/deploy")] = []string{"deploy/kcl/main.k"}
	g.Web = BuildWebGraph(webFiles(), func(p string) (string, bool) { s, ok := webSrc[p]; return s, ok })
	g.ElectronText = map[string]string{
		"electron/test/release.test.js": `fs.readFileSync(path.join(REPO_ROOT, '.github/workflows/release.yml'))`,
	}
	return g
}

func path0(n string) string { return n[strings.LastIndex(n, "/")+1:] }

var webSrc = map[string]string{
	"frontends/web/src/lib/leaf.ts":                       `export const x = 1`,
	"frontends/web/src/lib/mid.ts":                        `import { x } from "./leaf"; export const y = x`,
	"frontends/web/src/lib/typeonly.ts":                   `import type { T } from "./leaf"; export type U = T`,
	"frontends/web/src/lib/dyn.ts":                        `export const load = () => import("./leaf")`,
	"frontends/web/src/lib/alias.ts":                      `import { y } from "@/lib/mid"; export const z = y`,
	"frontends/web/src/lib/__tests__/leaf.test.ts":        `import { x } from "../leaf"`,
	"frontends/web/src/lib/__tests__/mid.test.ts":         `import { y } from "../mid"`,
	"frontends/web/src/lib/__tests__/alias.test.ts":       `import { z } from "@/lib/alias"`,
	"frontends/web/src/lib/__tests__/typeonly.test.ts":    `import { U } from "../typeonly"`,
	"frontends/web/src/lib/__tests__/mock.test.ts":        `vi.mock("../leaf", () => ({}))`,
	"frontends/web/src/lib/__tests__/unrelated.test.ts":   `import "../unrelated"`,
	"frontends/web/src/lib/unrelated.ts":                  `export {}`,
	"frontends/web/src/lib/__tests__/guard.test.ts":       "readdirSync(path.resolve(__dirname, '..'))",
	"frontends/web/src/lib/__tests__/readscss.test.ts":    "readFileSync(path.resolve(__dirname, '../../index.css'))",
	"frontends/web/src/lib/__tests__/readsgo.test.ts":     "resolve(process.cwd(), '../../internal/db/core/trigger.go')",
	"frontends/web/src/index.css":                         ``,
	"frontends/web/src/gen/reliant/v1/chat_pb.ts":         `export {}`,
	"frontends/web/src/lib/__tests__/genclient.test.ts":   `import "../../gen/reliant/v1/chat_pb"`,
	"frontends/web/e2e/observability.spec.ts":             `test("x")`,
	"frontends/web/src/components/index.ts":               `export * from "./Button"`,
	"frontends/web/src/components/Button.tsx":             `export const Button = 1`,
	"frontends/web/src/components/__tests__/btn.test.tsx": `import { Button } from ".."`,
}

func webFiles() []string {
	out := make([]string, 0, len(webSrc))
	for p := range webSrc {
		out = append(out, p)
	}
	return out
}

func classify(paths ...string) *Plan {
	return classifyIn(testGraph(), paths...)
}

func classifyIn(g *Graph, paths ...string) *Plan {
	var ch []Change
	for _, p := range paths {
		ch = append(ch, Change{Path: p})
	}
	return Classify(ch, g)
}

// noWalkers is the test graph without the tree-walking guard package, whose
// "runs on any Go change" rule would otherwise appear in every selection.
func noWalkers() *Graph {
	g := testGraph()
	g.Walkers = map[string]bool{}
	return g
}

func goPkgs(pl *Plan) []string { return pl.Go.Packages }

func TestGoReverseDependencies(t *testing.T) {
	pl := classifyIn(noWalkers(), "internal/leaf/leaf.go")
	want := []string{"./cmd/app", "./internal/leaf", "./internal/mid"}
	if got := goPkgs(pl); !slices.Equal(got, want) {
		t.Fatalf("leaf code change selects %v, want %v", got, want)
	}
	if pl.Go.Full {
		t.Fatalf("leaf change must not be full: %v", pl.Go.Reasons)
	}
	if pl.Web.Full || len(pl.Web.Tests) != 0 {
		t.Fatalf("a Go change selects no web tests, got %v", pl.Web.Tests)
	}
}

func TestGoTestFileSelectsOnlyItsOwnPackage(t *testing.T) {
	pl := classifyIn(noWalkers(), "internal/leaf/leaf_test.go")
	if got, want := goPkgs(pl), []string{"./internal/leaf"}; !slices.Equal(got, want) {
		t.Fatalf("a _test.go change selects %v, want only %v", got, want)
	}
}

func TestGoTaggedFileSelectsNothing(t *testing.T) {
	pl := classify("internal/leaf/live_test.go")
	for _, p := range goPkgs(pl) {
		if p == "./internal/leaf" || p == "./cmd/app" {
			t.Fatalf("a build-tagged test must not select %s", p)
		}
	}
}

func TestGoAnyGoChangeSelectsTreeWalkers(t *testing.T) {
	pl := classify("internal/other/other.go")
	if !slices.Contains(goPkgs(pl), "./internal/guard") {
		t.Fatalf("a package that walks every Go file must run on any Go change, got %v", goPkgs(pl))
	}
}

// A walker that only walking selected runs its walking tests (GoPlan.Run),
// not its whole suite: internal/db's two guards took 109-247s of its suite
// in every merge gate. A walker a change reaches runs whole.
func TestGoWalkerSelectedOnlyForWalkingRunsItsWalkingTests(t *testing.T) {
	g := testGraph()
	g.WalkerRun = map[string]string{mod + "/internal/guard": "^(TestEveryFileIsGuarded)$"}
	pl := classifyIn(g, "internal/other/other.go")
	if got := pl.Go.Run["./internal/guard"]; got != "^(TestEveryFileIsGuarded)$" || !slices.Contains(goPkgs(pl), "./internal/guard") {
		t.Fatalf("walker selected only for walking: run %q, packages %v", got, goPkgs(pl))
	}
	if _, ok := pl.Go.Run["./internal/other"]; ok {
		t.Fatalf("a changed package runs whole: %v", pl.Go.Run)
	}
	pl = classifyIn(g, "internal/guard/guard.go")
	if _, ok := pl.Go.Run["./internal/guard"]; ok {
		t.Fatalf("a changed walker runs whole, got run %v", pl.Go.Run)
	}
	// A walker with a walking helper (no WalkerRun entry) runs whole.
	g.WalkerRun = nil
	if pl = classifyIn(g, "internal/other/other.go"); len(pl.Go.Run) != 0 {
		t.Fatalf("a helper-walker runs whole, got run %v", pl.Go.Run)
	}
}

func TestIsTreeWalker(t *testing.T) {
	// The markers are split across literals, as the opt-out is: this file's
	// package stays a walker by its other files, not by this table.
	walkDir, lsFiles, goExt := "filepath.Walk"+"Dir(", `"ls-`+`files"`, `".`+`go"`
	readDir, parse, up, optOut := "os.Read"+"Dir(", "parser.Parse"+"File(", `".`+`."`, "// test-affected:"+"not-a-tree-walker"
	for _, tc := range []struct {
		src  string
		want bool
	}{
		{walkDir + `root, fn); strings.HasSuffix(p, ` + goExt + `)`, true},
		{`exec.Command("git", ` + lsFiles + `); strings.HasSuffix(f, ` + goExt + `)`, true},
		{`exec.Command("git", ` + lsFiles + `)`, false}, // lists files, reads no Go source
		// Every test file (internal/viewertest), gen/'s connect stubs.
		{walkDir + `root, fn) // strings.HasSuffix(p, "_test` + `.go")`, true},
		{walkDir + `gen, fn) // strings.HasSuffix(p, ".connect` + `.go")`, true},
		// A fixture's file name is not a suffix filter.
		{walkDir + `dir, fn); os.WriteFile(filepath.Join(dir, "main` + `.go"), b, 0o644)`, false},
		// The import graph from the repository root, not the own directory.
		{`root := filepath.Join(` + up + `, ` + up + `); ` + readDir + `dir); ` + parse + `f) // ` + goExt, true},
		{readDir + `"."); ` + parse + `f) // ` + goExt, false},
		// A walk of its own fixture opts out.
		{walkDir + "src, fn) // " + goExt + " " + optOut, false},
	} {
		if got := isTreeWalker(tc.src); got != tc.want {
			t.Errorf("isTreeWalker(%q) = %v, want %v", tc.src, got, tc.want)
		}
	}
}

// The repo-wide guards found from their sources, read from the real tree (by
// this process, so a cached pass is never stale), with the tests that walk.
func TestTreeWalkersAreDetected(t *testing.T) {
	for dir, want := range map[string]bool{
		"internal/architecture": true,
		"internal/viewertest":   true, // walks every _test.go file
		"internal/diskwatch":    false,
	} {
		if got := readPackageSources(filepath.Join("..", "..", dir), dir).walker; got != want {
			t.Errorf("%s: walker = %v, want %v", dir, got, want)
		}
	}
	src := readPackageSources(filepath.Join("..", "..", "internal", "viewertest"), "internal/viewertest")
	if !slices.Contains(src.walkerTests, "TestEveryMatrixServiceIsRun") || src.walkerHelper {
		t.Errorf("internal/viewertest: walking tests %v (helper %v), want its matrix test named", src.walkerTests, src.walkerHelper)
	}
}

// `test-affected walkers` (control-plane's guards-walkers): each walking
// package with the tests its walking files declare, or the whole package when
// one of them declares none.
func TestTreeWalkersListsTheWalkingTests(t *testing.T) {
	dir := t.TempDir()
	walkDir, goExt := "filepath.Walk"+"Dir(", `".`+`go"`
	for name, body := range map[string]string{
		"go.mod":                "module example.test/m\n\ngo 1.22\n",
		"guard/guard.go":        "package guard\n",
		"guard/guard_test.go":   "package guard\n\nimport \"testing\"\n\n// " + walkDir + "root) " + goExt + "\nfunc TestInventory(t *testing.T) {}\n\nfunc TestBan(t *testing.T) {}\n",
		"guard/other_test.go":   "package guard\n\nimport \"testing\"\n\nfunc TestOther(t *testing.T) {}\n",
		"helper/helper.go":      "package helper\n",
		"helper/helper_test.go": "package helper\n\n// " + walkDir + "root) " + goExt + "\nfunc walk() {}\n",
		"plain/plain.go":        "package plain\n",
		"plain/plain_test.go":   "package plain\n\nimport \"testing\"\n\nfunc TestPlain(t *testing.T) {}\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := TreeWalkers(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"./guard\t^(TestBan|TestInventory)$", "./helper\t"}; !slices.Equal(got, want) {
		t.Errorf("TreeWalkers = %q, want %q", got, want)
	}
}

func TestGoEmbeddedFileFansOutLikeCode(t *testing.T) {
	pl := classify("internal/fixture/data/x.json")
	if !slices.Contains(goPkgs(pl), "./internal/fixture") {
		t.Fatalf("an embedded file selects its package, got %v", goPkgs(pl))
	}
}

func TestGoReaderSelectsTheTestThatNamesTheFile(t *testing.T) {
	pl := classify("deploy/kcl/main.k")
	if got, want := goPkgs(pl), []string{"./internal/deploy"}; !slices.Equal(got, want) {
		t.Fatalf("deploy/kcl/main.k selects %v, want %v", got, want)
	}
	if pl.Go.Full {
		t.Fatal("a data file a test names must not force the full run")
	}
}

func TestMigrationReachesOnlyDBBackedTests(t *testing.T) {
	pl := classify("db/migrations/20261101000000_x.up.sql")
	if got, want := goPkgs(pl), []string{"./internal/db"}; !slices.Equal(got, want) {
		t.Fatalf("a migration selects %v, want %v", got, want)
	}
	if pl.Go.Full {
		t.Fatalf("a migration must not force the full run: %v", pl.Go.Reasons)
	}
}

func TestPinsAndConfigForceFull(t *testing.T) {
	cases := []struct {
		path  string
		lanes []lane
	}{
		// The docs generators build against go.mod's pins too (cli.md
		// documents forge's command tree). Without the planner's judgement
		// (Graph.GoModGen, gomodgen_test.go) both codegen lanes run.
		{"go.mod", []lane{laneGo, laneForgeGen, laneDocGen}},
		{"go.sum", []lane{laneGo, laneForgeGen, laneDocGen}},
		// The codegen lanes run through the Taskfile; the test lanes do not.
		{"Taskfile.yml", []lane{laneForgeGen, laneDocGen}},
		// The forge pin and forge's own config reach Go and codegen, never a
		// vitest file or electron: a forge bump must not run the whole web lane.
		{"forge.yaml", []lane{laneGo, laneForgeGen}},
		{"frontends/web/package.json", []lane{laneWeb, laneWebBuild}},
		{"frontends/web/pnpm-lock.yaml", []lane{laneWeb, laneWebBuild}},
		{"frontends/web/vite.config.ts", []lane{laneWeb, laneWebBuild}},
		// vite.config.ts's test sizing (timeouts) reads it.
		{"frontends/web/vitest-load.ts", []lane{laneWeb, laneWebBuild}},
		{"frontends/web/src/test/setup.ts", []lane{laneWeb, laneWebBuild}},
		{"package-lock.json", []lane{laneWeb, laneElectron, laneWebBuild}},
		{"proto/buf.yaml", []lane{laneGo, laneWeb, laneForgeGen, laneWebBuild}},
		// buf's root configuration reaches tests only through the code it
		// generates, which the diff carries (or forge-generate fails).
		{"buf.yaml", []lane{laneForgeGen}},
		{"buf.gen.controlplane.yaml", []lane{laneForgeGen}},
		{"buf.gen.controlplane-mobile.yaml", []lane{laneForgeGen}},
		// changes.yaml likewise reaches tests only through its generated accessors.
		{"changes.yaml", []lane{laneForgeGen}},
	}
	for _, tc := range cases {
		pl := classify(tc.path)
		for _, l := range allLanes {
			want := slices.Contains(tc.lanes, l)
			var got bool
			switch l {
			case laneGo:
				got = pl.Go.Full
			case laneWeb:
				got = pl.Web.Full
			case laneElectron:
				got = pl.Electron.Full
			case laneForgeGen:
				got = pl.ForgeGen.Full
			case laneDocGen:
				got = pl.DocGen.Full
			case laneWebBuild:
				got = pl.WebBuild.Full
			}
			if got != want {
				t.Errorf("%s: lane %s full = %v, want %v", tc.path, l, got, want)
			}
		}
	}
}

func TestUnclaimedPathFailsSafe(t *testing.T) {
	pl := classify("some-new-top-level-thing/x.dat")
	if !pl.Go.Full || !pl.Web.Full || !pl.Electron.Full || !pl.ForgeGen.Full || !pl.DocGen.Full {
		t.Fatalf("a path nothing claims must run everything: go=%v web=%v electron=%v forge-generate=%v docs-generate=%v", pl.Go.Full, pl.Web.Full, pl.Electron.Full, pl.ForgeGen.Full, pl.DocGen.Full)
	}
	if !strings.Contains(strings.Join(pl.Go.Reasons, " "), "some-new-top-level-thing/x.dat") {
		t.Fatalf("the reason must name the path: %v", pl.Go.Reasons)
	}
}

func TestInertPathsSelectNothing(t *testing.T) {
	for _, p := range []string{"docs/automations/overview.mdx", "README.md", ".github/workflows/ci.yml", "research/x/PLAN.md"} {
		pl := classify(p)
		if pl.Go.Full || pl.Web.Full || len(pl.Go.Packages) != 0 || len(pl.Web.Tests) != 0 {
			t.Errorf("%s selected something: go=%v/%v web=%v/%v", p, pl.Go.Full, pl.Go.Packages, pl.Web.Full, pl.Web.Tests)
		}
	}
}

// cp#2189: unclaimed, each of these ran every lane in full (23 of 60 merge
// gates in one day did so for no other reason). Claimed, each selects only
// the tests that read it: the service catalog none (forge-generate judges
// it), the demo files the tests naming them.
func TestServiceCatalogAndDemoFilesSelectOnlyTheirReaders(t *testing.T) {
	g := testGraph()
	src := maps.Clone(webSrc)
	src["frontends/web/src/demo/__tests__/fixtures.test.ts"] = `const read = (p) => readFileSync(resolve(WEB, p));
read("scripts/demo/capture-forge-scaffold.mjs"); read("scripts/demo/capture-forge-scaffold.sh")`
	files := slices.Collect(maps.Keys(src))
	g.Web = BuildWebGraph(files, func(p string) (string, bool) { s, ok := src[p]; return s, ok })
	// The demo scripts are web code (.mjs) under frontends/web/: like any web
	// module they also run the tests that walk its directories (guard.test.ts).
	const walker = "src/lib/__tests__/guard.test.ts"
	for p, want := range map[string][]string{
		"gen/forge_service_catalog.json":                        nil,
		"frontends/web/scripts/demo/capture-forge-scaffold.mjs": {"src/demo/__tests__/fixtures.test.ts", walker},
		"frontends/web/scripts/demo/capture-forge-scaffold.sh":  {"src/demo/__tests__/fixtures.test.ts", walker},
	} {
		for _, mode := range []string{ReachAll, ReachDirect} {
			pl := ClassifyReach([]Change{{Path: p}}, g, mode)
			if pl.Go.Full || pl.Web.Full || pl.Electron.Full || pl.DocGen.Full {
				t.Errorf("%s (%s) is claimed: no lane may run in full: go=%v web=%v electron=%v docs-generate=%v (%v)",
					p, mode, pl.Go.Full, pl.Web.Full, pl.Electron.Full, pl.DocGen.Full, pl.Go.Reasons)
			}
			if len(pl.Go.Packages) != 0 {
				t.Errorf("%s (%s): no Go test reads it, got %v", p, mode, pl.Go.Packages)
			}
			if !slices.Equal(pl.Web.Tests, want) {
				t.Errorf("%s (%s): web tests %v, want %v", p, mode, pl.Web.Tests, want)
			}
		}
	}
	// The catalog is forge generate's output: the no-op check still runs.
	if pl := classifyIn(g, "gen/forge_service_catalog.json"); !pl.ForgeGen.Full || strings.Contains(strings.Join(pl.ForgeGen.Reasons, " "), "fail-safe") {
		t.Errorf("the service catalog runs forge-generate as its output, not as the fail-safe: %v", pl.ForgeGen.Reasons)
	}
}

func TestForgeInputsRunForgeGenerate(t *testing.T) {
	for _, p := range []string{
		"proto/reliant/v1/chat.proto", "db/migrations/20261101000000_x.up.sql", "internal/vault/contract.go",
		"internal/vault/doc.go", "internal/handlers/chat/rpc_send.go", "internal/vault/mock_gen.go",
		"gen/forge_descriptor.json", "deploy/observability/x.json", ".forge/hashes.json",
		"forge.yaml", "go.mod", "internal/handlers/chat/handlers_crud_ops_gen_test.go",
		// Generated files outside gen/ and src/gen/: a merge with main can
		// leave one stale, and only generate re-renders it.
		"frontends/web/src/hooks/chat-service-hooks_gen.ts", "internal/handlers/chat/handlers_scaffold_gen_test.go",
	} {
		pl := classify(p)
		if !pl.ForgeGen.Full {
			t.Errorf("%s is a forge generate input or output: the forge-generate lane must run", p)
		}
		if !strings.Contains(strings.Join(pl.ForgeGen.Reasons, " "), p) {
			t.Errorf("%s: the reason must name the path: %v", p, pl.ForgeGen.Reasons)
		}
	}
	// A handler package's hand-written tests: forge reads none of them.
	g := testGraph()
	chat := mod + "/internal/handlers/chat"
	g.DirPkg["internal/handlers/chat"] = chat
	g.TestDeps[chat] = map[string]bool{chat: true}
	for _, f := range []string{"rpc_send_test.go", "handlers_scaffold_send_test.go"} {
		g.Files["internal/handlers/chat/"+f] = FileInfo{Pkg: chat, Kind: KindTest}
	}
	for _, p := range []string{"internal/leaf/leaf.go", "frontends/web/src/lib/leaf.ts", "electron/src/menu-shortcuts.js", "docs/x.md", ".github/workflows/ci.yml",
		"internal/handlers/chat/rpc_send_test.go", "internal/handlers/chat/handlers_scaffold_send_test.go"} {
		if pl := classifyIn(g, p); pl.ForgeGen.Full {
			t.Errorf("%s is not a forge input: forge-generate must not run (%v)", p, pl.ForgeGen.Reasons)
		}
	}
}

func TestForgeInputClaimsNothingForTheTestLanes(t *testing.T) {
	// deploy/observability is claimed by the data rule: being a forge output
	// must not change what the test lanes select for it.
	pl := classify("deploy/observability/x.json")
	if pl.Go.Full || pl.Web.Full || pl.Electron.Full {
		t.Fatalf("a forge input must not widen the test lanes: go=%v web=%v electron=%v", pl.Go.Full, pl.Web.Full, pl.Electron.Full)
	}
}

// A flake quarantine entry only narrows what the gates run (every go test
// skips it): it must not trip the fail-safe that runs every lane in full.
func TestQuarantineEntryWidensNoLane(t *testing.T) {
	pl := classify("ci/quarantine/go/internal/leaf/TestFlaky.yaml")
	if pl.Go.Full || pl.Web.Full || pl.Electron.Full {
		t.Fatalf("a quarantine entry must not widen the test lanes: go=%v %v web=%v electron=%v",
			pl.Go.Full, pl.Go.Reasons, pl.Web.Full, pl.Electron.Full)
	}
}

// The hand edit #1228 made: SKILL.md is generated (tools/docgen/assembler), so
// editing it must run the docs check, which regenerates it and fails.
func TestHandEditedSkillMDRunsTheDocsCheck(t *testing.T) {
	const skill = "internal/skills/catalog/builtin/workflow-builder/SKILL.md"
	pl := classify(skill)
	if !pl.DocGen.Full {
		t.Fatalf("%s is a docs generator's output: the docs-generate lane must run", skill)
	}
	if !strings.Contains(strings.Join(pl.DocGen.Reasons, " "), skill) {
		t.Fatalf("the reason must name the path: %v", pl.DocGen.Reasons)
	}
	if pl.Go.Full || pl.Web.Full || pl.Electron.Full || pl.ForgeGen.Full {
		t.Fatalf("a docs output must not widen the other lanes: go=%v web=%v electron=%v forge-generate=%v", pl.Go.Full, pl.Web.Full, pl.Electron.Full, pl.ForgeGen.Full)
	}
}

func TestUnrelatedWebChangeSkipsTheDocsCheck(t *testing.T) {
	for _, p := range []string{"frontends/web/src/lib/leaf.ts", "frontends/web/src/lib/__tests__/leaf.test.ts", "frontends/web/e2e/observability.spec.ts"} {
		if pl := classify(p); pl.DocGen.Full {
			t.Errorf("%s reaches no docs generator: docs-generate must not run (%v)", p, pl.DocGen.Reasons)
		}
	}
}

func TestDocGenInputsRunTheDocsCheck(t *testing.T) {
	for _, tc := range []struct{ path, why string }{
		{"tools/docgen/cli/main.go", "a docs generator reads or writes it"},
		{"generated/docs-source/reference/cli.md", "a docs generator reads or writes it"},
		{"docs/reference/cli.mdx", "a docs generator reads or writes it"},
		{"docs/changelog.mdx", "a docs generator reads or writes it"},
		{"docs/data/releases/v1.yaml", "a docs generator reads or writes it"},
		{"config/shortcuts.yaml", "a docs generator reads or writes it"},
		{"frontends/web/src/store/shortcutsData.generated.ts", "a docs generator reads or writes it"},
		{"scripts/generate-mintlify-reference.py", "a docs generator reads or writes it"},
		// Compiled into a generator, directly or transitively, or embedded by
		// a package that is.
		{"internal/leaf/leaf.go", "tools/docgen/cli compiles internal/leaf"},
		{"internal/fixture/data/x.json", "tools/docgen/cli compiles internal/fixture"},
		// A proto, through the gen/ package it regenerates.
		{"proto/reliant/v1/chat.proto", "tools/docgen/cli compiles gen/reliant/v1"},
		// A Go file the graph no longer lists, in a compiled package.
		{"internal/mid/gone.go", "tools/docgen/cli compiles internal/mid"},
	} {
		pl := classify(tc.path)
		if !pl.DocGen.Full {
			t.Errorf("%s: the docs-generate lane must run", tc.path)
			continue
		}
		if want := tc.path + ": " + tc.why; !slices.Contains(pl.DocGen.Reasons, want) {
			t.Errorf("%s: reasons %v, want %q", tc.path, pl.DocGen.Reasons, want)
		}
	}
	// Not in any generator's build: another package, a test file, a
	// build-tagged file, docs prose.
	for _, p := range []string{"internal/other/other.go", "internal/leaf/leaf_test.go", "internal/leaf/live_test.go", "docs/automations/overview.mdx", ".github/workflows/ci.yml"} {
		if pl := classify(p); pl.DocGen.Full {
			t.Errorf("%s reaches no docs generator: docs-generate must not run (%v)", p, pl.DocGen.Reasons)
		}
	}
}

func TestElectronChangeRunsElectronOnly(t *testing.T) {
	pl := classify("electron/src/menu-shortcuts.js")
	if !pl.Electron.Full {
		t.Fatal("electron source change must run the electron lane")
	}
	if pl.Go.Full || pl.Web.Full {
		t.Fatal("electron source change must not widen other lanes")
	}
}

func TestElectronTestNamingAWorkflowRunsWhenItChanges(t *testing.T) {
	pl := classify(".github/workflows/release.yml")
	if !pl.Electron.Full {
		t.Fatalf("electron/test/release.test.js reads release.yml: the electron lane must run")
	}
}

func TestWebSelectsImportersTransitively(t *testing.T) {
	pl := classify("frontends/web/src/lib/leaf.ts")
	want := []string{
		"src/lib/__tests__/alias.test.ts", "src/lib/__tests__/leaf.test.ts", "src/lib/__tests__/mid.test.ts", "src/lib/__tests__/mock.test.ts",
	}
	got := pl.Web.Tests
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("leaf.ts change must select %s (transitive importer, alias, or vi.mock); got %v", w, got)
		}
	}
	if slices.Contains(got, "src/lib/__tests__/unrelated.test.ts") {
		t.Errorf("unrelated test selected: %v", got)
	}
	if slices.Contains(got, "src/lib/__tests__/typeonly.test.ts") {
		t.Errorf("type-only imports are erased (verbatimModuleSyntax) and must not be an edge: %v", got)
	}
}

func TestWebDynamicImportIsAnEdge(t *testing.T) {
	g := testGraph()
	g.Web = BuildWebGraph(append(webFiles(), "frontends/web/src/lib/__tests__/dyn.test.ts"), func(p string) (string, bool) {
		if p == "frontends/web/src/lib/__tests__/dyn.test.ts" {
			return `import { load } from "../dyn"`, true
		}
		s, ok := webSrc[p]
		return s, ok
	})
	pl := Classify([]Change{{Path: "frontends/web/src/lib/leaf.ts"}}, g)
	if !slices.Contains(pl.Web.Tests, "src/lib/__tests__/dyn.test.ts") {
		t.Fatalf("import() must be followed: %v", pl.Web.Tests)
	}
}

func TestWebDirectoryIndexResolves(t *testing.T) {
	pl := classify("frontends/web/src/components/Button.tsx")
	if !slices.Contains(pl.Web.Tests, "src/components/__tests__/btn.test.tsx") {
		t.Fatalf("an import of a directory must resolve to its index: %v", pl.Web.Tests)
	}
}

func TestWebTestFileSelectsItself(t *testing.T) {
	pl := classify("frontends/web/src/lib/__tests__/unrelated.test.ts")
	if got, want := pl.Web.Tests, []string{"src/lib/__tests__/unrelated.test.ts"}; !slices.Equal(got, want) {
		t.Fatalf("a changed test selects itself: %v want %v", got, want)
	}
}

func TestWebFileReadingTestsFollowTheirInput(t *testing.T) {
	pl := classify("frontends/web/src/index.css")
	if !slices.Contains(pl.Web.Tests, "src/lib/__tests__/readscss.test.ts") {
		t.Fatalf("a test that reads index.css must run when it changes: %v", pl.Web.Tests)
	}
	pl = classify("internal/db/core/trigger.go")
	if !slices.Contains(pl.Web.Tests, "src/lib/__tests__/readsgo.test.ts") {
		t.Fatalf("a web test that reads a Go source must run when it changes: %v", pl.Web.Tests)
	}
}

func TestWebTreeWalkersRunOnAnySourceChange(t *testing.T) {
	pl := classify("frontends/web/src/lib/unrelated.ts")
	if !slices.Contains(pl.Web.Tests, "src/lib/__tests__/guard.test.ts") {
		t.Fatalf("a test that reads whole directories must run on any web source change: %v", pl.Web.Tests)
	}
}

// TestBuildIsEveryPackageWhoseBuildContainsAChange pins the build phase's
// set: every package compiling a changed one, at any distance and whatever
// the test reach (a deferred package must still fail to COMPILE before the
// merge), and nothing a test-only change cannot affect.
func TestBuildIsEveryPackageWhoseBuildContainsAChange(t *testing.T) {
	pkg := func(n string) string { return mod + "/" + n }
	g := testGraph()
	set := func(p string, deps ...string) {
		g.BuildDeps[pkg(p)] = map[string]bool{pkg(p): true}
		for _, d := range deps {
			g.BuildDeps[pkg(p)][pkg(d)] = true
		}
	}
	set("internal/leaf")
	set("internal/mid", "internal/leaf")
	set("cmd/app", "internal/mid", "internal/leaf")
	set("internal/other")
	for _, reach := range []string{ReachAll, ReachDirect} {
		pl := ClassifyReach([]Change{{Path: "internal/leaf/leaf.go"}}, g, reach)
		if want := []string{"./cmd/app", "./internal/leaf", "./internal/mid", "./tools/docgen/cli"}; !slices.Equal(pl.Go.Build, want) {
			t.Errorf("reach %s: build %v, want %v", reach, pl.Go.Build, want)
		}
	}
	if pl := ClassifyReach([]Change{{Path: "internal/leaf/leaf_test.go"}}, g, ReachDirect); len(pl.Go.Build) != 0 {
		t.Errorf("a test-only change compiles no package (its test binary does): %v", pl.Go.Build)
	}
	if pl := classifyIn(g, "go.work"); !pl.Go.Full || len(pl.Go.Build) != 0 {
		t.Errorf("a full Go lane builds ./... (Build empty): full=%v build=%v", pl.Go.Full, pl.Go.Build)
	}
}

// TestWebDeletedModuleSelectsWhatStillReachesIt: deleting a module does not
// run every vitest file (it did: 71 of 97 full web runs in the merge queue).
// Its former importers changed too and select their own tests; a module that
// still imports it resolves against the base tree's file list and selects the
// tests reaching it.
func TestWebDeletedModuleSelectsWhatStillReachesIt(t *testing.T) {
	g := testGraph()
	// leaf.ts is deleted: it is absent from disk (read fails) but present in
	// the file list, which holds the base tree's paths too.
	g.Web = BuildWebGraph(webFiles(), func(p string) (string, bool) {
		if p == "frontends/web/src/lib/leaf.ts" {
			return "", false
		}
		s, ok := webSrc[p]
		return s, ok
	})
	pl := Classify([]Change{{Path: "frontends/web/src/lib/leaf.ts", Deleted: true}}, g)
	if pl.Web.Full {
		t.Fatalf("a deleted module must not force the full web lane: %v", pl.Web.Reasons)
	}
	for _, w := range []string{"src/lib/__tests__/leaf.test.ts", "src/lib/__tests__/mid.test.ts", "src/lib/__tests__/mock.test.ts", "src/lib/__tests__/guard.test.ts"} {
		if !slices.Contains(pl.Web.Tests, w) {
			t.Errorf("%s still reaches the deleted leaf.ts (or walks the tree) and must run; got %v", w, pl.Web.Tests)
		}
	}
	if slices.Contains(pl.Web.Tests, "src/lib/__tests__/unrelated.test.ts") {
		t.Errorf("unrelated test selected: %v", pl.Web.Tests)
	}
	pl = Classify([]Change{{Path: "frontends/web/src/lib/__tests__/leaf.test.ts", Deleted: true}}, testGraph())
	if pl.Web.Full || len(pl.Web.Tests) != 0 {
		t.Fatalf("a deleted TEST file selects nothing: full=%v tests=%v", pl.Web.Full, pl.Web.Tests)
	}
}

// TestWebReachDirect pins the merge tier's web fan-out, the same cut as the
// Go lane's: a changed module runs the tests that import it and the tests of
// the modules importing it by name; tests further away are Deferred.
//
//	leaf.ts <- mid.ts <- alias.ts <- alias.test.ts   (3 edges: deferred)
//	        <- mid.test.ts via mid.ts                (2 edges: runs)
//	        <- leaf.test.ts, mock.test.ts            (1 edge: runs)
func TestWebReachDirect(t *testing.T) {
	direct := ClassifyReach([]Change{{Path: "frontends/web/src/lib/leaf.ts"}}, testGraph(), ReachDirect)
	for _, w := range []string{"src/lib/__tests__/leaf.test.ts", "src/lib/__tests__/mid.test.ts", "src/lib/__tests__/mock.test.ts", "src/lib/__tests__/guard.test.ts"} {
		if !slices.Contains(direct.Web.Tests, w) {
			t.Errorf("direct: %s must run; got %v", w, direct.Web.Tests)
		}
	}
	if slices.Contains(direct.Web.Tests, "src/lib/__tests__/alias.test.ts") {
		t.Errorf("direct: alias.test.ts is three imports from leaf.ts and must be deferred; got %v", direct.Web.Tests)
	}
	if want := []string{"src/lib/__tests__/alias.test.ts"}; !slices.Equal(direct.Web.Deferred, want) || direct.Web.Reach != ReachDirect {
		t.Errorf("direct: reach %q deferred %v, want direct %v", direct.Web.Reach, direct.Web.Deferred, want)
	}
	// A hub (more than webHubFanout tests within two edges) runs only the
	// tests that import or mock it by name.
	g := testGraph()
	src := map[string]string{"frontends/web/src/store/hub.ts": `export const s = 1`,
		"frontends/web/src/store/__tests__/hub.test.ts": `import { s } from "../hub"`}
	for i := 0; i <= webHubFanout; i++ {
		src[fmt.Sprintf("frontends/web/src/c/C%d.tsx", i)] = `import { s } from "@/store/hub"`
		src[fmt.Sprintf("frontends/web/src/c/__tests__/C%d.test.tsx", i)] = fmt.Sprintf(`import "../C%d"`, i)
	}
	files := slices.Collect(maps.Keys(src))
	g.Web = BuildWebGraph(files, func(p string) (string, bool) { s, ok := src[p]; return s, ok })
	hub := ClassifyReach([]Change{{Path: "frontends/web/src/store/hub.ts"}}, g, ReachDirect)
	if want := []string{"src/store/__tests__/hub.test.ts"}; !slices.Equal(hub.Web.Tests, want) {
		t.Errorf("direct: a hub runs only its by-name importers' tests: %v, want %v", hub.Web.Tests, want)
	}
	if len(hub.Web.Deferred) != webHubFanout+1 {
		t.Errorf("direct: the hub's %d further tests are deferred, got %d", webHubFanout+1, len(hub.Web.Deferred))
	}
	if all := ClassifyReach([]Change{{Path: "frontends/web/src/store/hub.ts"}}, g, ReachAll); len(all.Web.Tests) != webHubFanout+2 {
		t.Errorf("all: every test reaching the hub runs, got %d", len(all.Web.Tests))
	}

	// Modules that are no hub alone but together reach more than
	// webNearBudget files at two edges: one edge from each.
	g = testGraph()
	src = map[string]string{}
	var changed []Change
	per := webNearBudget/3 + 1 // three modules, each under the hub line
	for m := 0; m < 3; m++ {
		mod := fmt.Sprintf("frontends/web/src/m%d.ts", m)
		src[mod] = `export const v = 1`
		src[fmt.Sprintf("frontends/web/src/__tests__/m%d.test.ts", m)] = fmt.Sprintf(`import "../m%d"`, m)
		for i := 0; i < per; i++ {
			src[fmt.Sprintf("frontends/web/src/c%d/C%d.tsx", m, i)] = fmt.Sprintf(`import { v } from "@/m%d"`, m)
			src[fmt.Sprintf("frontends/web/src/c%d/__tests__/C%d.test.tsx", m, i)] = fmt.Sprintf(`import "../C%d"`, i)
		}
		changed = append(changed, Change{Path: mod})
	}
	if per > webHubFanout {
		t.Fatalf("fixture: %d importers per module makes each a hub; lower it", per)
	}
	files = slices.Collect(maps.Keys(src))
	g.Web = BuildWebGraph(files, func(p string) (string, bool) { s, ok := src[p]; return s, ok })
	wide := ClassifyReach(changed, g, ReachDirect)
	if want := []string{"src/__tests__/m0.test.ts", "src/__tests__/m1.test.ts", "src/__tests__/m2.test.ts"}; !slices.Equal(wide.Web.Tests, want) || wide.Web.Edges != 1 {
		t.Errorf("direct: past webNearBudget each module runs only its by-name tests: edges %d, %v, want %v", wide.Web.Edges, wide.Web.Tests, want)
	}
	if narrow := ClassifyReach(changed[:1], g, ReachDirect); len(narrow.Web.Tests) != per+1 || narrow.Web.Edges != 2 {
		t.Errorf("direct: one such module alone keeps two edges: edges %d, %d tests, want %d", narrow.Web.Edges, len(narrow.Web.Tests), per+1)
	}

	all := classify("frontends/web/src/lib/leaf.ts")
	if !slices.Contains(all.Web.Tests, "src/lib/__tests__/alias.test.ts") || len(all.Web.Deferred) != 0 || all.Web.Reach != ReachAll {
		t.Errorf("all: tests %v deferred %v reach %q: every importer's test must run", all.Web.Tests, all.Web.Deferred, all.Web.Reach)
	}
	// A changed test runs whatever its distance, and a proto's generated
	// client fans out under the same cut.
	pl := ClassifyReach([]Change{{Path: "frontends/web/src/lib/__tests__/alias.test.ts"}}, testGraph(), ReachDirect)
	if !slices.Equal(pl.Web.Tests, []string{"src/lib/__tests__/alias.test.ts"}) {
		t.Errorf("direct: a changed test selects itself: %v", pl.Web.Tests)
	}
	pl = ClassifyReach([]Change{{Path: "proto/reliant/v1/chat.proto"}}, testGraph(), ReachDirect)
	if !slices.Contains(pl.Web.Tests, "src/lib/__tests__/genclient.test.ts") {
		t.Errorf("direct: a proto change must run the tests importing its client: %v", pl.Web.Tests)
	}
}

func TestPlaywrightSpecsRunNoVitest(t *testing.T) {
	pl := classify("frontends/web/e2e/observability.spec.ts")
	if pl.Web.Full || len(pl.Web.Tests) != 0 {
		t.Fatalf("a Playwright spec is not a vitest input: full=%v tests=%v", pl.Web.Full, pl.Web.Tests)
	}
}

func TestProtoSelectsItsGeneratedClients(t *testing.T) {
	pl := classify("proto/reliant/v1/chat.proto")
	if !slices.Contains(goPkgs(pl), "./gen/reliant/v1") {
		t.Fatalf("a proto must select its generated Go package: %v", goPkgs(pl))
	}
	if !slices.Contains(pl.Web.Tests, "src/lib/__tests__/genclient.test.ts") {
		t.Fatalf("a proto must select the web tests importing its generated client: %v", pl.Web.Tests)
	}
	if pl.Go.Full {
		t.Fatalf("a proto with a known generated package must not force full: %v", pl.Go.Reasons)
	}
}

func TestProtoWithoutGeneratedPackageFailsSafe(t *testing.T) {
	pl := classify("proto/brandnew/v1/x.proto")
	if !pl.Go.Full {
		t.Fatal("a proto whose generated package is unknown must run the whole Go lane")
	}
}

func TestSelectorChangesItsOwnPackageTests(t *testing.T) {
	g := testGraph()
	g.DirPkg["tools/test-affected"] = mod + "/tools/test-affected"
	g.Files["tools/test-affected/plan.go"] = FileInfo{Pkg: mod + "/tools/test-affected", Kind: KindCode}
	g.TestDeps[mod+"/tools/test-affected"] = map[string]bool{mod + "/tools/test-affected": true}
	pl := Classify([]Change{{Path: "tools/test-affected/plan.go"}}, g)
	if pl.Go.Full {
		t.Fatalf("the selector's own source is a Go package: %v", pl.Go.Reasons)
	}
	if !slices.Contains(goPkgs(pl), "./tools/test-affected") {
		t.Fatalf("got %v", goPkgs(pl))
	}
}

func TestMatchGlob(t *testing.T) {
	cases := []struct {
		pat, p string
		want   bool
	}{
		{"proto/**", "proto/reliant/v1/a.proto", true},
		{"proto/**/*.proto", "proto/reliant/v1/a.proto", true},
		{"proto/**/*.proto", "proto/a.proto", true},
		{"**/*.md", "a/b/c.md", true},
		{"**/*.md", "c.md", true},
		{"frontends/web/tsconfig*.json", "frontends/web/tsconfig.app.json", true},
		{"frontends/web/tsconfig*.json", "frontends/web/src/tsconfig.json", false},
		{"go.mod", "sub/go.mod", false},
		{".air*.toml", ".air.api.toml", true},
	}
	for _, tc := range cases {
		if got := matchGlob(tc.pat, tc.p); got != tc.want {
			t.Errorf("matchGlob(%q, %q) = %v, want %v", tc.pat, tc.p, got, tc.want)
		}
	}
}

func TestEveryRuleIdIsUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range rules {
		if seen[r.id] {
			t.Errorf("duplicate rule id %q", r.id)
		}
		seen[r.id] = true
		if len(r.patterns) == 0 {
			t.Errorf("rule %q has no patterns", r.id)
		}
		if len(r.full) > 0 && r.reason == "" {
			t.Errorf("rule %q forces full without a reason", r.id)
		}
	}
}

// DB-backed tests run under -short (each gets its own copy of a migrated
// template on pgtest's server), so a package a migration selects runs in the
// one go step with every other, with no database configuration in its env.
func TestRunnerStepsUseExplicitFilesAndRunDBTestsInline(t *testing.T) {
	pl := classify("internal/leaf/leaf.go", "db/migrations/20261101000000_x.up.sql", "frontends/web/src/lib/leaf.ts")
	r := &runner{root: "/repo"}
	steps := r.steps(pl, laneSet("go,web,electron"))
	var names []string
	for _, s := range steps {
		names = append(names, s.name)
	}
	if !slices.Equal(names, []string{"go", "web"}) {
		t.Fatalf("steps = %v, want [go web]", names)
	}
	for _, s := range steps {
		joined := strings.Join(s.argv, " ")
		switch s.name {
		case "go":
			if !slices.Contains(s.argv, "./internal/db") || !slices.Contains(s.argv, "./internal/leaf") {
				t.Errorf("the go step must run the migration's DB package beside the code change's: %s", joined)
			}
			if !strings.Contains(joined, "-short") || strings.Contains(joined, "./...") {
				t.Errorf("go step = %s", joined)
			}
			if len(s.env) != 0 {
				t.Errorf("the go step needs no environment of its own; got %v", s.env)
			}
		case "web":
			if !strings.HasPrefix(joined, "npx vitest run ") || !strings.Contains(joined, " src/lib/__tests__/leaf.test.ts") {
				t.Errorf("web step must hand vitest explicit files: %s", joined)
			}
		}
	}
}

func TestRunnerFullLanesRunEverything(t *testing.T) {
	pl := classify("go.mod", "frontends/web/package.json")
	steps := (&runner{root: "/repo"}).steps(pl, laneSet("go,web"))
	var got []string
	for _, s := range steps {
		got = append(got, strings.Join(s.argv, " "))
	}
	if len(got) != 3 || !strings.HasPrefix(got[0], "pnpm install --frozen-lockfile --lockfile-only") ||
		!strings.HasSuffix(got[1], "./...") || got[2] != "npx vitest run" {
		t.Fatalf("full lanes = %v", got)
	}
}

// A changed manifest or lockfile proves `npm ci` still accepts it, before any
// test runs against the node_modules already on disk (reliant #1343 shipped a
// lockfile every fresh install rejected, with every local test green).
func TestLockfileChangeChecksTheInstallFirst(t *testing.T) {
	r := &runner{root: "/repo"}
	for _, tc := range []struct {
		path, lanes, dir, lock string
	}{
		{"frontends/web/package.json", "web", "/repo/frontends/web", pnpmLock},
		{"frontends/web/pnpm-lock.yaml", "web", "/repo/frontends/web", pnpmLock},
		{"frontends/web/pnpm-workspace.yaml", "web", "/repo/frontends/web", pnpmLock},
		{"electron/pnpm-lock.yaml", "electron", "/repo/electron", pnpmLock},
		{"electron/pnpm-workspace.yaml", "electron", "/repo/electron", pnpmLock},
		{"pnpm-lock.yaml", "electron", "/repo", pnpmLock},
		{"tools/protoc-gen-es/package.json", "forge-generate", "/repo/tools/protoc-gen-es", pnpmLock},
	} {
		steps := r.steps(classify(tc.path), laneSet(tc.lanes))
		if len(steps) == 0 || strings.Join(steps[0].argv, " ") != strings.Join(lockfileArgv(tc.lock), " ") || steps[0].dir != tc.dir {
			t.Errorf("%s: the first step must be the lockfile check in %s: %+v", tc.path, tc.dir, steps)
		}
	}
	// The check belongs to the lanes that install from that project.
	for _, s := range r.steps(classify("frontends/web/pnpm-lock.yaml"), laneSet("go,electron")) {
		if strings.HasPrefix(s.name, "npm lockfile") {
			t.Errorf("-lanes without web must not check the web lockfile: %+v", s)
		}
	}
	// Both files of one project are one check.
	pl := classify("frontends/web/package.json", "frontends/web/pnpm-lock.yaml")
	if len(pl.Lockfiles) != 1 || pl.Lockfiles[0].Why != "changed: package.json, pnpm-lock.yaml" {
		t.Errorf("one project, one check: %+v", pl.Lockfiles)
	}
	// A package.json that is not an npm project (a fixture, a vendored package) is not one.
	if pl := classify("frontends/web/src/test/fixtures/package.json"); len(pl.Lockfiles) != 0 {
		t.Errorf("not an npm project: %+v", pl.Lockfiles)
	}
}

// npmProjects must name every committed lockfile, or a project's drift goes
// unchecked; and every entry must still be a project. Globbing (rather than
// `git ls-files`) keeps the test cache-sound: the test process reads the
// directories itself.
func TestNPMProjectsNameEveryLockfile(t *testing.T) {
	// The repository root and two levels below it, minus node_modules and
	// hidden directories. Not filepath.Glob("*/*/<lock>"): that lists every
	// second-level directory, .forge/ included, and Go's test cache keys this
	// test on each listing's entries and their mtimes, so every recorded test
	// run (a new .forge/tests/runs/<id>/, scripts/test-capture.sh) made it miss
	// the cache. No project keeps a lockfile in a hidden directory.
	subdirs := func(d string) []string {
		entries, err := os.ReadDir(filepath.Join(repoRoot, d))
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && e.Name() != "node_modules" {
				out = append(out, path.Join(d, e.Name()))
			}
		}
		return out
	}
	candidates := []string{"."}
	for _, d := range subdirs(".") {
		candidates = append(candidates, d)
		candidates = append(candidates, subdirs(d)...)
	}
	found := map[string]string{}
	for _, d := range candidates {
		for _, lock := range []string{npmLock, pnpmLock} {
			if _, err := os.Stat(filepath.Join(repoRoot, d, lock)); err == nil {
				found[d] = lock
			}
		}
	}
	for dir, lock := range found {
		if p, ok := npmProjects[dir]; !ok {
			t.Errorf("%s/%s is in no npmProjects entry: add it with the lanes that install from it", dir, lock)
		} else if p.lockfile != lock {
			t.Errorf("npmProjects says %s commits %s, the tree has %s", dir, p.lockfile, lock)
		}
	}
	for dir, p := range npmProjects {
		if found[dir] == "" {
			t.Errorf("npmProjects names %s, which has no %s", dir, p.lockfile)
		}
	}
}

// A FULL lane is a whole-module run and queues for a host heavy slot; a scoped
// run is the inner loop and never does.
func TestRunnerRunsOnlyFullLanesInAHeavySlot(t *testing.T) {
	r := &runner{root: "/repo", slot: []string{"forge", "machine", "slot", "run", "--class", "heavy", "--"}}
	for _, s := range r.steps(classify("go.mod", "frontends/web/package.json"), laneSet("go,web")) {
		if strings.HasPrefix(s.name, "npm lockfile") {
			continue // a ~10s check, not a lane
		}
		if joined := strings.Join(s.argv, " "); !strings.HasPrefix(joined, "forge machine slot run --class heavy -- ") {
			t.Errorf("full step %q runs outside a heavy slot: %s", s.name, joined)
		}
	}
	for _, s := range r.steps(classify("internal/leaf/leaf.go", "frontends/web/src/lib/leaf.ts"), laneSet("go,web")) {
		if s.argv[0] == "forge" {
			t.Errorf("scoped step %q queues for a heavy slot: %s", s.name, strings.Join(s.argv, " "))
		}
	}
}

func TestRunnerRunsTheForgeGenerateCheckFirst(t *testing.T) {
	pl := classify("internal/vault/contract.go")
	steps := (&runner{root: "/repo"}).steps(pl, laneSet("go,web,electron,forge-generate"))
	if len(steps) == 0 || strings.Join(steps[0].argv, " ") != "task generate:check" || steps[0].dir != "/repo" {
		t.Fatalf("the forge-generate check must run first, from the repo root: %+v", steps)
	}
	for _, s := range (&runner{root: "/repo"}).steps(pl, laneSet("go")) {
		if strings.Contains(strings.Join(s.argv, " "), "generate:check") {
			t.Fatal("-lanes go must not run the forge-generate check")
		}
	}
}

func TestRunnerRunsTheDocsCheckAfterForgeAndBeforeTests(t *testing.T) {
	pl := classify("internal/vault/contract.go", "internal/leaf/leaf.go")
	r := &runner{root: "/repo", slot: []string{"forge", "machine", "slot", "run", "--class", "heavy", "--"}}
	var got []string
	for _, s := range r.steps(pl, laneSet("go,web,electron,forge-generate,docs-generate")) {
		got = append(got, strings.Join(s.argv, " "))
	}
	if len(got) < 3 || got[0] != "task generate:check" ||
		got[1] != "forge machine slot run --class heavy -- task generate:docs:check" {
		t.Fatalf("the docs check runs second (after forge, before the tests), in a heavy slot: %v", got)
	}
	for _, s := range r.steps(pl, laneSet("go,forge-generate")) {
		if strings.Contains(strings.Join(s.argv, " "), "generate:docs:check") {
			t.Fatal("-lanes without docs-generate must not run the docs check")
		}
	}
}

func TestNothingToRunRunsNothing(t *testing.T) {
	pl := classify("docs/x.md")
	if steps := (&runner{root: "/repo"}).steps(pl, laneSet("go,web,electron,forge-generate,docs-generate")); len(steps) != 0 {
		t.Fatalf("an inert diff runs nothing, got %v", steps)
	}
}

// TestReachDirect pins the merge tier's fan-out: a changed package runs its
// own tests and those of the packages importing it by name; deeper dependents
// are Deferred to the full lane, which ReachAll (the default) still runs.
func TestReachDirect(t *testing.T) {
	pkg := func(n string) string { return mod + "/" + n }
	g := testGraph()
	g.DirectImports = map[string]map[string]bool{
		pkg("internal/mid"): {pkg("internal/leaf"): true},
		pkg("cmd/app"):      {pkg("internal/mid"): true},
	}
	direct := ClassifyReach([]Change{{Path: "internal/leaf/leaf.go"}}, g, ReachDirect)
	if want := []string{"./internal/guard", "./internal/leaf", "./internal/mid"}; !slices.Equal(direct.Go.Packages, want) {
		t.Errorf("direct: packages %v, want %v", direct.Go.Packages, want)
	}
	if want := []string{"./cmd/app"}; !slices.Equal(direct.Go.Deferred, want) || direct.Go.Reach != ReachDirect {
		t.Errorf("direct: reach %q deferred %v, want direct %v", direct.Go.Reach, direct.Go.Deferred, want)
	}
	all := classifyIn(g, "internal/leaf/leaf.go")
	if want := []string{"./cmd/app", "./internal/guard", "./internal/leaf", "./internal/mid"}; !slices.Equal(all.Go.Packages, want) || len(all.Go.Deferred) != 0 || all.Go.Reach != ReachAll {
		t.Errorf("all: packages %v deferred %v reach %q, want %v", all.Go.Packages, all.Go.Deferred, all.Go.Reach, want)
	}
	// A migration still reaches every DB-backed package, however far.
	mig := ClassifyReach([]Change{{Path: "db/migrations/20260101000000_x.up.sql"}}, g, ReachDirect)
	if !slices.Contains(mig.Go.Packages, "./internal/db") {
		t.Errorf("direct: a migration must still select the DB-backed packages, got %v", mig.Go.Packages)
	}
}

// TestReachDirectWithinTheTransitiveBudget pins the merge gate's
// -go-reach-cap: when the dependents beyond the direct cut number at most the
// budget, they run too and the plan says reach all; above it they stay
// Deferred, exactly as a plain ReachDirect plan.
func TestReachDirectWithinTheTransitiveBudget(t *testing.T) {
	pkg := func(n string) string { return mod + "/" + n }
	g := testGraph()
	g.DirectImports = map[string]map[string]bool{
		pkg("internal/mid"): {pkg("internal/leaf"): true},
		pkg("cmd/app"):      {pkg("internal/mid"): true},
	}
	within := ClassifyReachCap([]Change{{Path: "internal/leaf/leaf.go"}}, g, ReachDirect, 1)
	if want := []string{"./cmd/app", "./internal/guard", "./internal/leaf", "./internal/mid"}; !slices.Equal(within.Go.Packages, want) {
		t.Errorf("within the budget: packages %v, want %v", within.Go.Packages, want)
	}
	if len(within.Go.Deferred) != 0 || within.Go.Reach != ReachAll || within.Go.ReachCap != 1 {
		t.Errorf("within the budget: reach %q cap %d deferred %v, want all, 1, none", within.Go.Reach, within.Go.ReachCap, within.Go.Deferred)
	}
	if why := within.Go.Why["./cmd/app"]; !strings.Contains(why, "transitively") || !strings.Contains(why, "leaf") {
		t.Errorf("a transitive selection must say so and name the change: %q", why)
	}
	// The budget never narrows what the direct cut selects.
	over := ClassifyReachCap([]Change{{Path: "internal/leaf/leaf.go"}}, g, ReachDirect, 0)
	plain := ClassifyReach([]Change{{Path: "internal/leaf/leaf.go"}}, g, ReachDirect)
	if !slices.Equal(over.Go.Packages, plain.Go.Packages) || !slices.Equal(over.Go.Deferred, []string{"./cmd/app"}) || over.Go.Reach != ReachDirect {
		t.Errorf("a 0 budget: packages %v deferred %v reach %q, want the direct plan %v", over.Go.Packages, over.Go.Deferred, over.Go.Reach, plain.Go.Packages)
	}
	g.TestDeps[pkg("cmd/other")] = map[string]bool{pkg("cmd/other"): true, pkg("cmd/app"): true, pkg("internal/mid"): true, pkg("internal/leaf"): true}
	hub := ClassifyReachCap([]Change{{Path: "internal/leaf/leaf.go"}}, g, ReachDirect, 1)
	if want := []string{"./cmd/app", "./cmd/other"}; !slices.Equal(hub.Go.Deferred, want) || hub.Go.Reach != ReachDirect {
		t.Errorf("over the budget: reach %q deferred %v, want direct %v", hub.Go.Reach, hub.Go.Deferred, want)
	}
}

// The composition root is a forge input (graph_gen.go, routes_gen.go,
// gen/forge_service_catalog.json are projected from it), its tests are not:
// #3499 changed only internal/app's wiring and main's generate check went red
// (control-plane#3571).
func TestCompositionRootRunsForgeGenerate(t *testing.T) {
	for _, p := range []string{"internal/app/compose.go", "internal/app/providers_worker.go"} {
		if pl := classify(p); !pl.ForgeGen.Full || pl.ForgeGen.HooksOnly {
			t.Errorf("%s: the whole forge-generate lane must run (full %v, hooks only %v)", p, pl.ForgeGen.Full, pl.ForgeGen.HooksOnly)
		}
	}
	g := testGraph()
	app := mod + "/internal/app"
	g.DirPkg["internal/app"] = app
	g.TestDeps[app] = map[string]bool{app: true}
	g.Files["internal/app/providers_worker_trigger_test.go"] = FileInfo{Pkg: app, Kind: KindTest}
	if pl := classifyIn(g, "internal/app/providers_worker_trigger_test.go"); pl.ForgeGen.Full {
		t.Errorf("internal/app's hand-written tests are not a forge input: %v", pl.ForgeGen.Reasons)
	}
}

// Deleting a whole Go package compiles the module (an importer left behind
// no longer builds) instead of falling back to every lane.
func TestDeletedGoPackageCompilesTheModule(t *testing.T) {
	pl := Classify([]Change{{Path: "internal/gone/gone.go", Deleted: true}, {Path: "internal/gone/gone_test.go", Deleted: true}}, noWalkers())
	if pl.Go.Full || pl.Web.Full || pl.Electron.Full {
		t.Fatalf("a deleted package must not force full lanes: go %v web %v electron %v", pl.Go.Reasons, pl.Web.Reasons, pl.Electron.Reasons)
	}
	if !slices.Equal(pl.Go.Build, []string{"./..."}) {
		t.Fatalf("build = %v, want the whole module", pl.Go.Build)
	}
	for _, f := range pl.Files {
		if f.Note == "UNCLAIMED" {
			t.Fatalf("%s left unclaimed", f.Path)
		}
	}
}

// sdk/go is a nested module: `go list ./...` never sees it, so no package owns
// its files and the "claimed by no rule" fail-safe would run every lane (web and
// electron included) for a doc edit. It is claimed, and it runs its own tests.
func TestSDKModuleChangeIsClaimedAndRunsItsOwnTests(t *testing.T) {
	pl := classify("sdk/go/reliant/runs.go")
	for _, f := range pl.Files {
		if f.Note == "UNCLAIMED" {
			t.Fatalf("%s fell through to the fail-safe: %+v", f.Path, f)
		}
	}
	if pl.Web.Full || pl.Electron.Full {
		t.Fatalf("an SDK edit forced the web or electron lane: web=%v electron=%v", pl.Web.Full, pl.Electron.Full)
	}
	if !pl.ForgeGen.Full {
		t.Fatal("the SDK holds forge's generated output; a change to it must run the no-op check")
	}

	r := &runner{root: "/repo"}
	steps := r.steps(pl, laneSet("go"))
	var sdk *step
	for i := range steps {
		if steps[i].name == "go (sdk module)" {
			sdk = &steps[i]
		}
	}
	if sdk == nil {
		t.Fatalf("no step runs the SDK module's tests: %+v", steps)
	}
	if sdk.dir != "/repo/sdk/go" || sdk.argv[len(sdk.argv)-1] != "./..." {
		t.Fatalf("SDK step = %+v", *sdk)
	}
}

// go.mod replaces the SDK with ./sdk/go (reliant#2824), so the app builds the
// SDK package an edit is in: the root packages containing it run, and the
// SDK's own test files select only the SDK module's step.
func TestSDKCodeChangeSelectsTheAppPackagesThatContainIt(t *testing.T) {
	g := noWalkers()
	sdkPkg := mod + "/sdk/go/reliant"
	g.TestDeps[mod+"/cmd/app"][sdkPkg] = true
	g.BuildDeps[mod+"/cmd/app"] = map[string]bool{mod + "/cmd/app": true, sdkPkg: true}

	pl := classifyIn(g, "sdk/go/reliant/runs.go")
	if got, want := goPkgs(pl), []string{"./cmd/app"}; !slices.Equal(got, want) {
		t.Fatalf("an SDK code change selects %v, want %v (the app package that contains it)", got, want)
	}
	if !slices.Contains(pl.Go.Build, "./cmd/app") {
		t.Fatalf("an SDK code change does not build the app package that contains it: %v", pl.Go.Build)
	}
	if pl.Go.Full {
		t.Fatalf("an SDK code change ran the whole Go lane: %v", pl.Go.Reasons)
	}

	if got := goPkgs(classifyIn(g, "sdk/go/reliant/runs_test.go")); len(got) != 0 {
		t.Fatalf("an SDK test file selected app packages %v; it runs in the SDK module's step", got)
	}
}

// A change that does not touch the SDK must not pay for its tests.
func TestSDKTestsAreNotRunForUnrelatedChanges(t *testing.T) {
	pl := classify("internal/leaf/leaf.go")
	r := &runner{root: "/repo"}
	for _, s := range r.steps(pl, laneSet("go")) {
		if s.name == "go (sdk module)" {
			t.Fatalf("an unrelated change ran the SDK module's tests: %+v", s)
		}
	}
}

// proto/public-api.txt is read by a Go test and judged by forge-generate; it is
// not proto tooling, and must not force the whole web suite.
func TestPublicAPIAllowlistDoesNotForceTheWebLane(t *testing.T) {
	pl := classify("proto/public-api.txt")
	if pl.Web.Full {
		t.Fatal("editing the public API allowlist forced the web lane")
	}
	if !pl.ForgeGen.Full {
		t.Fatal("the allowlist decides what is generated into the SDK; forge-generate must judge it")
	}
}

// A re-vendor of control-plane's protos rewrites proto-vendor/controlplane/SOURCE,
// a provenance line no generator reads: it must not make the Go and web lanes
// FULL (a web-only branch carrying one ran the merge gate for 9-18 minutes,
// obs report 45b750b5). The vendored protos still select their own clients,
// and forge-generate still judges the regenerated output.
func TestVendoredSourceDoesNotForceTheGoAndWebLanes(t *testing.T) {
	pl := classify("proto-vendor/controlplane/SOURCE")
	if pl.Go.Full || pl.Web.Full {
		t.Fatalf("SOURCE forced go=%v web=%v", pl.Go.Full, pl.Web.Full)
	}
	if !pl.ForgeGen.Full {
		t.Fatal("SOURCE is part of the vendored tree generate reads; forge-generate must judge it")
	}
	// The vendored tree's real configuration still regenerates every client.
	if pl := classify("proto-vendor/controlplane/buf.yaml"); !pl.Go.Full || !pl.Web.Full {
		t.Fatalf("proto-vendor/controlplane/buf.yaml: go=%v web=%v, want both FULL", pl.Go.Full, pl.Web.Full)
	}
}
