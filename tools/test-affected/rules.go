// Copyright (c) 2025 Reliant Labs
package main

import (
	"path"
	"strings"
)

// lane is one test runner the selector can narrow.
type lane string

const (
	laneGo       lane = "go"
	laneWeb      lane = "web"
	laneMobile   lane = "mobile"
	laneElectron lane = "electron"
	// laneForgeGen is not a test runner: it runs the pinned `forge generate`
	// and fails if that changes anything (task generate:check).
	laneForgeGen lane = "forge-generate"
	// laneDocGen is not a test runner either: it runs every docs generator
	// and fails if that changes anything (task generate:docs:check).
	laneDocGen lane = "docs-generate"
	// laneMigOrder is not a test runner either: it fails a migration added on
	// this branch whose version is at or below origin/main's newest
	// (migrationorder.go).
	laneMigOrder lane = "migration-order"
	// laneWebBuild is not a test runner either: it builds the renderer as a
	// release does (frontends/web's production `vite build`) and verifies the
	// bundle. vitest and tsc -b cannot see what only the bundler resolves:
	// #2829's supabase-js bump imported `node:module`, passed both, and
	// failed the release gate's webbuild.
	laneWebBuild lane = "web-build"
)

var allLanes = []lane{laneGo, laneWeb, laneMobile, laneElectron, laneForgeGen, laneDocGen, laneMigOrder, laneWebBuild}

// webBuildInputs are the files the renderer's release build reads that are
// not web sources: its vite config, the plugins that config imports, and its
// HTML entry. A change to the web lane's dependencies or build config (the
// web-config and node-toolchain rules: package.json, pnpm-lock.yaml, ...)
// runs the build too, through the web lane's FULL reasons.
var webBuildInputs = []string{
	"frontends/web/vite.config.ts", "frontends/web/vite-plugin-*.ts", "frontends/web/index.html",
}

// forgeInputs are the paths `forge generate` reads (protos, migrations,
// contract.go interfaces, package directives in doc.go, handler packages, the
// pins) or writes (gen/, *_gen.go, the handler
// mocks and harnesses, deploy/observability, .forge's records), and what its
// forge.yaml generate.hooks read or write other than compiled Go (the
// control-plane contract and its buf template, the integration projection
// specs and upstream schema, the hook outputs). A change to one runs the
// forge-generate lane: a hand edit of an output is drift too. The Go a hook
// generator compiles is not listed: Classify derives it from the graph
// (forgeHookGenerators). Neither are go.mod and go.sum: forge generate reads
// them, but a change to them selects the lane only when it can change what
// the generators write (Graph.GoModGen, gomodgen.go).
//
// They are deliberately not rules: a rule claims a path for the test lanes,
// and these claim nothing there, so a path only they name still fails safe.
// The blind spot is a `//forge:` directive in a Go file that is not doc.go;
// CI's "forge generate is a no-op" job checks the whole tree regardless.
var forgeInputs = []string{
	"forge.yaml", "buf.yaml", "buf.gen.yaml",
	// The Forge Changes declaration: forge generate writes its typed
	// accessors (internal/changes/changes_gen.go, frontends/web/src/lib/changes_gen.ts).
	"changes.yaml",
	"proto/**", "db/**",
	"**/contract.go", "**/doc.go", "internal/handlers/**",
	// The composition root: forge reads compose.go and the providers into
	// internal/app/graph_gen.go, routes_gen.go and gen/forge_service_catalog.json.
	// #3499 changed only internal/app's wiring and main's generate check went
	// red on the catalog (control-plane#3571).
	"internal/app/**",
	// Every forge output, as the merge gate's gen_re names them: a changed
	// generated file runs generate, which re-renders it before build and
	// test judge it (a merge with main can leave one a step behind, and
	// frontends/web/src/hooks/*_gen.ts sits outside every directory below).
	"**/*_gen.go", "**/*_gen_test.go", "**/*_gen.ts", "**/*_gen_test.ts", "**/*_gen.test.ts",
	"**/*_gen.json", "**/*_gen.ndjson", "**/*_gen.k",
	// The native app's buf output, its template, and the manifests that pin
	// the local protoc-gen-es plugin forge generate runs.
	"frontends/mobile/src/gen/**", "frontends/mobile/src/hooks/index.ts", "frontends/mobile/buf.gen.yaml",
	"frontends/mobile/package.json", "frontends/mobile/pnpm-lock.yaml", "frontends/mobile/pnpm-workspace.yaml",
	"gen/**", "frontends/web/src/gen/**", "internal/config/**", "deploy/**",
	// The public protos are generated into the SDK module too
	// (buf.gen.sdk-go.yaml), and proto/public-api.txt decides which rpcs get a
	// client. proto/** above already covers the allowlist; this is the
	// generated half.
	"sdk/go/gen/**",
	".forge/hashes.json", ".forge/scaffolded.json", ".forge/disowned.json",
	// generate.hooks: controlplane-client, sdk-ts-gen.
	"proto-vendor/**", "buf.gen.controlplane.yaml", "buf.gen.controlplane-mobile.yaml", "frontends/mobile/src/gen-controlplane/**", "scripts/proto-generate-atomic.sh",
	"buf.gen.sdk-ts.yaml", "sdk/ts/src/gen/**",
	// generate.hooks: sdk-engine-ts-gen, openapi-engine.
	"buf.gen.sdk-engine-ts.yaml", "sdk/ts/engine/src/gen/**",
	"scripts/openapi-generate.sh", "openapi/engine.yaml",
	// generate.hooks: sdk-go-gen, sdk-aliases.
	"buf.gen.sdk-go.yaml", "scripts/sdk-go-gen.sh", "tools/sdkalias/**",
	"tools/protoc-gen-es/package.json", "tools/protoc-gen-es/pnpm-lock.yaml", "tools/protoc-gen-es/pnpm-workspace.yaml",
	// generate.hooks: the go:generate outputs, the manifest schemas, and the
	// integration projections' specs, upstream schema and catalog output.
	"internal/workflow/yaml/bindings_generated.go",
	"internal/llm/tools/toolcatalog/catalog_generated.go",
	"internal/integrations/manifest/schema/*.schema.json",
	"internal/integrations/webhook/*/projection/**",
	"internal/integrations/webhook/*/zz_projection_generated.go",
	"internal/integrations/catalog/**",
	"tools/integrationgen/upstream/**",
	"scripts/openapi-generate.sh", "openapi/engine.yaml",
}

// forgeHookGenerators are the programs forge.yaml's generate.hooks run (a
// `go generate` directive's command, or the `go run` target): a change to the
// code any of them compiles changes what they write, so it runs the
// forge-generate lane. TestForgeHookGeneratorsMatchForgeYAML holds this list
// to forge.yaml.
var forgeHookGenerators = []string{
	"internal/workflow/yaml/cmd/yamlbindingsgen",
	"internal/llm/tools/cmd/toolconfiggen",
	"internal/integrations/manifest/schema/cmd/schemagen",
	"tools/integrationgen",
	"tools/sdkalias",
}

// forgeHookOf names the forge.yaml hook that runs each generator
// (ForgeGenPlan.Hooks). TestForgeHookGeneratorsMatchForgeYAML holds it to
// forge.yaml too.
var forgeHookOf = map[string]string{
	"internal/workflow/yaml/cmd/yamlbindingsgen":          "yaml-bindings",
	"internal/llm/tools/cmd/toolconfiggen":                "tool-catalog",
	"internal/integrations/manifest/schema/cmd/schemagen": "manifest-schema",
	"tools/integrationgen":                                "integrations",
	"tools/sdkalias":                                      "sdk-aliases",
}

// forgeInputsExcept are paths under forgeInputs that forge generate neither
// reads nor writes: a handler package's hand-written tests. forge scans a
// handler package's non-test files for the rpcs already implemented
// (codegen.ScanExistingMethods skips _test.go), and of its tests reads only
// its own one-shot scaffold tests, to warn when one names a pb type that no
// longer exists (a warning, never a write). The tests it generates
// (*_gen_test.go) stay inputs: a hand edit to one is drift. A handler test
// fix selected the whole forge generate, ~5 minutes on the loaded host.
// internal/app's hand-written tests are the same: forge reads its providers
// and compose.go, never its tests.
var forgeInputsExcept = []string{"internal/handlers/**/*_test.go", "internal/app/**/*_test.go"}

func isForgeInput(p string) bool {
	if strings.HasSuffix(p, "_gen_test.go") {
		return true
	}
	for _, pat := range forgeInputsExcept {
		if matchGlob(pat, p) {
			return false
		}
	}
	for _, pat := range forgeInputs {
		if matchGlob(pat, p) {
			return true
		}
	}
	return false
}

// docGenPaths are what the docs generators (Taskfile.yml's generate:docs:
// tools/docgen and scripts/generate-mintlify-reference.py) read or write
// other than compiled Go: their recipes' arguments and the paths their sources
// name. A change to one runs the docs-generate lane: a hand edit of an output
// is drift too (reliant #1228 edited SKILL.md; regenerating reverted it).
//
// The Go they compile is not listed: Classify derives it from the graph (the
// build deps of every tools/docgen package, embedded files included), and a
// .proto through the gen/ package it regenerates.
// TestDocGenTargetsCoverEveryDocsGenerator checks this list against the
// Taskfile's docs tasks and the generators' sources.
//
// Like forgeInputs, these are not rules: they claim nothing for the test lanes.
var docGenPaths = []string{
	// The generators. go.mod and go.sum, the module they build against, are
	// judged by Graph.GoModGen (gomodgen.go): a move of a module a generator
	// compiles runs the lane, and so does a forge bump (cli.md documents
	// forge's whole command tree).
	"tools/docgen/**", "scripts/generate-mintlify-reference.py",
	// Inputs read at run time.
	"config/shortcuts.yaml",                    // generate-shortcuts
	"internal/workflow/scenario/types.go",      // generate-scenario-schema parses it
	"internal/workflow/builtin/presets/*.yaml", // generate-presets
	"docs/data/releases/**",                    // generate-changelog
	// Outputs (generated/docs-source/** is also read: by the assembler and the
	// Mintlify conversion).
	"generated/docs-source/**",
	"docs/reference/*.mdx",
	"docs/changelog.mdx",
	"frontends/web/src/store/shortcutsData.generated.ts",
	"internal/workflow/runtime/schema/field_descriptions.go",
	"internal/skills/catalog/builtin/workflow-builder/SKILL.md",
}

func isDocGenPath(p string) bool {
	for _, pat := range docGenPaths {
		if matchGlob(pat, p) {
			return true
		}
	}
	return false
}

// rule claims paths and says what a change to them selects. A path claimed by
// no rule and by no Go package forces the full run: that is the fail-safe.
// Rules are a union: a path may match several and gets all of their effects.
type rule struct {
	id       string
	patterns []string
	except   []string

	// full: a change here cannot be judged by a subset in these lanes; reason
	// is printed. A lane absent from full is unaffected by the rule.
	full   []lane
	reason string

	// noGraph: do not also map the file to the Go package owning its directory.
	noGraph bool
	// replacedModule: the file is in a nested Go module that the root go.mod
	// replaces with its directory (sdk/go). The root's `go list` does not list
	// its packages, but the root's packages depend on them by import path, so
	// a non-test .go file is a code change to <module>/<its directory>.
	replacedModule bool
	// protoGen: map proto/<dir>/x.proto to gen/<dir> (Go) and frontends/web/src/gen/<dir>.
	protoGen bool
	// dbFan: select every package with DB-backed tests.
	dbFan bool
	// webSrc: the file is a web module (or a file a module imports): run the
	// vitest tests that import it.
	webSrc bool
	// electron: run the electron tests.
	electron bool
	// forgePin: when the diff's go.mod, go.sum and forge.yaml carry only a
	// forge pin move (Graph.ForgePin), this rule leaves its pin file's Go
	// lane to the forge packages that changed instead of running it full
	// (forgepin.go). Its other lanes are unchanged.
	forgePin bool
	// note is printed in the plan, to explain a claim that selects nothing.
	note string
}

func (r *rule) matches(p string) bool {
	hit := false
	for _, pat := range r.patterns {
		if matchGlob(pat, p) {
			hit = true
			break
		}
	}
	if !hit {
		return false
	}
	for _, pat := range r.except {
		if matchGlob(pat, p) {
			return false
		}
	}
	return true
}

// rules is the table dev-docs/testing-affected.md prints.
var rules = []rule{
	{
		id: "go-toolchain",
		patterns: []string{
			"go.mod", "go.sum", "go.work", "go.work.sum", "tools/tools.go",
		},
		full:   []lane{laneGo},
		reason: "a Go dependency or toolchain pin changed (a subset cannot judge a new version)",
		// A forge pin bump moves only forge's own lines: forge's source at
		// both versions says which of its packages changed, and the
		// packages reaching those judge it (#3645's ran the whole lane, 41
		// minutes of merge gate).
		forgePin: true,
	},
	{
		id: "node-toolchain",
		patterns: []string{
			"package.json", "package-lock.json", "pnpm-lock.yaml", ".nvmrc", ".npmrc",
		},
		full:   []lane{laneWeb, laneElectron},
		reason: "a root Node manifest or toolchain pin changed",
	},
	{
		// The app's own workspace: the root manifests are not its, the Node
		// pin is.
		id:       "node-version",
		patterns: []string{".nvmrc"},
		full:     []lane{laneMobile},
		reason:   "the Node pin changed",
	},
	{
		id: "web-config",
		patterns: []string{
			"frontends/web/package.json", "frontends/web/pnpm-lock.yaml", "frontends/web/pnpm-workspace.yaml", "frontends/web/.nvmrc",
			"frontends/web/vite.config.ts", "frontends/web/vitest-load.ts", "frontends/web/tsconfig*.json", "frontends/web/tailwind.config.js", "frontends/web/postcss.config.js",
			"frontends/web/src/test/setup.ts",
			// pnpm-workspace.yaml's patchedDependencies: a patch rewrites an
			// installed dependency that any vitest file may load.
			"frontends/web/patches/**",
			// frontends/web installs sdk/ts as a workspace member: its manifest is
			// part of web's lockfile and dependency graph.
			"sdk/ts/package.json",
		},
		full:   []lane{laneWeb},
		reason: "web build/test configuration or dependencies changed (every vitest file runs through it)",
	},
	{
		id:       "electron",
		patterns: []string{"electron/**"},
		electron: true,
	},
	{
		// buf's configuration reaches the tests only through the code buf
		// generates. That code is committed: a change that regenerates it
		// selects its own packages and clients, and one that does not is
		// what the forge-generate lane (a no-op check) fails. Running every
		// lane for it cost three merge-queue gates the whole web suite.
		id: "global-config",
		patterns: []string{
			"buf.yaml", "buf.gen.yaml", "buf.gen.controlplane.yaml", "buf.gen.controlplane-mobile.yaml", "buf.gen.sdk-ts.yaml", "buf.gen.sdk-engine-ts.yaml", "buf.gen.sdk-go.yaml",
		},
		full:   []lane{laneForgeGen},
		reason: "buf's generation configuration changed: the generated code must match it",
	},
	{
		// changes.yaml (Forge Changes) reaches code only through the typed
		// accessors forge generates from it, which the diff carries (or the
		// forge-generate lane fails), exactly like buf's configuration above.
		id:       "changes-declaration",
		patterns: []string{"changes.yaml"},
		full:     []lane{laneForgeGen},
		reason:   "the Forge Changes declaration changed: its generated accessors must match it",
	},
	{
		// The Taskfile is what the codegen lanes run: `task generate:forge`
		// and `task generate:docs`. The Go, web and electron lanes do not go through it
		// (they run go test, vitest and npm test themselves), so a Taskfile
		// edit no longer runs the whole module, every vitest file and
		// electron before a merge (17+ minutes); `task test` itself is
		// judged by the release gate (dev-docs/merge-and-release-gates.md).
		id:       "task-runner",
		patterns: []string{"Taskfile.yml"},
		full:     []lane{laneForgeGen, laneDocGen},
		reason:   "the task runner the codegen lanes run changed",
	},
	{
		// The forge pin (forge_version) and forge's own config reach the Go
		// code forge generates and lints, and nothing vitest or electron
		// runs. It changes on every forge bump, several a day, and running
		// every vitest file for each cost four runners.
		id:       "forge-config",
		patterns: []string{"forge.yaml"},
		full:     []lane{laneGo, laneForgeGen},
		reason:   "the forge pin or forge's configuration changed",
		forgePin: true,
	},
	{
		id:       "proto-source",
		patterns: []string{"proto/**/*.proto", "proto-vendor/**/*.proto"},
		protoGen: true,
		note:     "regenerates its Go and TypeScript clients",
	},
	{
		id:       "proto-config",
		patterns: []string{"proto/**", "proto-vendor/**"},
		// public-api.txt is read by internal/buildmode's tests and regenerates
		// through buf.gen.sdk-go.yaml's filters; the forge-generate lane judges it, so
		// it does not force the web suite. proto-vendor/controlplane/SOURCE
		// names the control-plane commit the vendored tree came from: only
		// task contract:controlplane:check reads it, no generator does, and
		// it changes on every re-vendor, whose protos select their own
		// clients (proto-source) and whose generated output forge-generate
		// judges.
		except: []string{"**/*.proto", "**/*.md", "proto/public-api.txt", "proto-vendor/controlplane/SOURCE"},
		full:   []lane{laneGo, laneWeb, laneMobile},
		reason: "proto tooling configuration changed (it regenerates every client)",
	},
	{
		// See proto-config's except. forge-generate still judges it: the whole
		// vendored tree is a generate.hooks input (forgeGenPaths).
		id:       "proto-vendor-source",
		patterns: []string{"proto-vendor/controlplane/SOURCE"},
		noGraph:  true,
		note:     "the vendored tree's control-plane commit: no generator reads it",
	},
	{
		id:       "migrations",
		patterns: []string{"db/migrations/**"},
		noGraph:  true,
		dbFan:    true,
		note:     "reaches only DB-backed tests",
	},
	{
		// @reliantlabs/sdk is a workspace member of frontends/web and the web app
		// compiles it from source (vite and tsc alias it), so a change to it can
		// change any vitest file; its own tests run in the web lane too
		// (frontends/web/vite.config.ts test.include).
		id:       "sdk-ts",
		patterns: []string{"sdk/ts/**"},
		full:     []lane{laneWeb},
		reason:   "@reliantlabs/sdk changed: the web app compiles it from source, and the web lane runs its tests",
	},
	{
		id:       "app-core-source",
		patterns: []string{"packages/app-core/src/**"},
		webSrc:   true,
		note:     "shared source: the web and native tests that import it run",
	},
	{
		id:       "app-core-config",
		patterns: []string{"packages/app-core/**"},
		except:   []string{"packages/app-core/src/**"},
		full:     []lane{laneWeb},
		reason:   "shared package configuration or fixtures changed",
	},
	{
		// What the mobile lane runs is decided from the app's own import
		// graph (mobilegraph.go); this claims the paths so they are not
		// unknown to the other lanes.
		id:       "mobile",
		patterns: []string{"frontends/mobile/**"},
		noGraph:  true,
		note:     "the native app: the mobile lane judges it",
	},
	{
		id:       "web-source",
		patterns: []string{"frontends/web/src/**", "frontends/web/vite-plugin-*.ts", "frontends/web/*.test.ts"},
		webSrc:   true,
	},
	{
		id:       "web-static",
		patterns: []string{"frontends/web/index.html", "frontends/web/public/**", "frontends/web/design-sandbox/**"},
		note:     "served assets: only tests that name the file run",
	},
	{
		// The public demo's capture scripts (run by hand after a forge bump,
		// never by vitest): the fixtures test reads the capture script's text, a web
		// module importing one reaches it through the import graph, and the
		// tests that walk frontends/web/ run as for any web module.
		// Unclaimed, each edit ran every lane in full (cp#2189: 8 of 60 merge
		// gates in one day).
		id:       "web-demo-scripts",
		patterns: []string{"frontends/web/scripts/demo/**"},
		webSrc:   true,
		note:     "the public demo's scripts: only tests that import or name the file run",
	},
	{
		// sdk/go is its own Go module (go.mod), which the root `go list ./...`
		// does not see, so no package owns its files. Its generated half is
		// forge's output (a forge input above), so a change runs
		// forge-generate; its own tests run as a step in the module (goSteps).
		// The app builds against this tree's sdk/go (go.mod replaces it with
		// ./sdk/go, reliant#2824), so a code change also selects the root
		// packages that contain the SDK package it is in.
		id:             "sdk-go",
		patterns:       []string{"sdk/go/**"},
		full:           []lane{laneForgeGen},
		reason:         "the SDK module changed: its generated protos must match proto/, and its own tests run in the module",
		noGraph:        true,
		replacedModule: true,
		note:           "sdk/go is its own Go module; its tests run with the Go lane, and the app packages that contain it run too",
	},
	{
		id: "web-inert",
		patterns: []string{
			"frontends/web/.gitignore", "frontends/web/README.md", "frontends/web/eslint.config.js", "frontends/web/eslint-rules/**", "frontends/web/stylelint.config.js",
			"frontends/web/playwright.config.ts", "frontends/web/playwright.visual.config.ts", "frontends/web/e2e/**",
		},
		note: "lint config and Playwright specs: no vitest file reads them (run Playwright separately)",
	},
	{
		// Data a Go test may read: claimed here so a path no test names is not
		// "unknown"; the reader scan finds the packages that do name it.
		id: "data",
		patterns: []string{
			"deploy/**", "config/**", "scripts/**", "e2e/**", "docker/**", "assets/**",
			// gen/forge_service_catalog.json is forge generate's output, read by
			// forge (deploy, obs) and by no test: the forge-generate lane judges
			// it. Unclaimed, it ran every lane in full (cp#2189: 19 of 60).
			"generated/**", "examples/**", "gen/forge_descriptor.json", "gen/forge_service_catalog.json", ".forge/**",
			"bindings_generated.go", "proto/public-api.txt",
			// The flake quarantine (scripts/quarantine.sh): an entry only
			// narrows what the gates run, so it selects no test of its own.
			// Unclaimed, every quarantine PR ran every lane in full.
			"ci/quarantine/**",
		},
		note: "data a test reads only if its sources name it",
	},
	{
		id: "inert",
		patterns: []string{
			"docs/**", "**/*.md", "**/*.mdx", "research/**", "dev-docs/**", "contributing/**",
			"LICENSE", "LICENSES.txt", ".license-allowlist-npm",
			".githooks/**", ".github/**", ".reliant/**", ".golangci.yml", ".goreleaser.yml",
			".gitignore", ".dockerignore", ".air*.toml", "Dockerfile*", "docker-compose*.yml",
			"tools/protoc-gen-es/**", "tmp/**",
		},
		note: "docs, lint config and CI plumbing: only tests that name the file run",
	},
}

// matchGlob matches a repo-relative slash path against a pattern whose
// segments are path.Match patterns; a `**` segment matches zero or more
// segments.
func matchGlob(pattern, p string) bool {
	return matchSegments(strings.Split(pattern, "/"), strings.Split(p, "/"))
}

func matchSegments(pat, segs []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			rest := pat[1:]
			if len(rest) == 0 {
				return true
			}
			for i := 0; i <= len(segs); i++ {
				if matchSegments(rest, segs[i:]) {
					return true
				}
			}
			return false
		}
		if len(segs) == 0 {
			return false
		}
		ok, err := path.Match(pat[0], segs[0])
		if err != nil || !ok {
			return false
		}
		pat, segs = pat[1:], segs[1:]
	}
	return len(segs) == 0
}

// isMigrationPath reports whether p is under db/migrations/, the directory the
// migration-order lane judges.
func isMigrationPath(p string) bool { return matchGlob("db/migrations/**", p) }
