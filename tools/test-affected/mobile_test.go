// Copyright (c) 2025 Reliant Labs
package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var mobileSrc = map[string]string{
	"packages/app-core/package.json":                         `{"exports":{"./rule":"./src/rule.ts","./other":"./src/other.ts"}}`,
	"packages/app-core/src/rule.ts":                          `export { x } from "./helper"`,
	"packages/app-core/src/helper.ts":                        `export const x = 1`,
	"packages/app-core/src/other.ts":                         `export const y = 1`,
	"packages/app-core/test/rule-fixture.ts":                 `export const fixture = 1`,
	"sdk/ts/src/client/index.ts":                             `export * from "./reducer.js"; import "#gen/v1/chat_pb.js"`,
	"sdk/ts/src/client/reducer.ts":                           `export const reduce = 1`,
	"sdk/ts/src/client/reducer.test.ts":                      `import { reduce } from "./reducer"`,
	"frontends/web/src/test/parity/fixtures.json":            `{}`,
	"frontends/mobile/src/gen/v1/chat_pb.ts":                 `export {}`,
	"frontends/mobile/src/gen-controlplane/s/v1/alert_pb.ts": `export {}`,
	"frontends/mobile/tests/alerts.test.ts":                  `import "../src/gen-controlplane/s/v1/alert_pb"`,
	"frontends/mobile/src/lib/rows.ts":                       `import { x } from "@reliantlabs/app-core/rule"`,
	"frontends/mobile/src/lib/typed.ts":                      `import type { T } from "@reliantlabs/app-core/other"`,
	"frontends/mobile/src/lib/chats.ts":                      `import { reduce } from "@reliantlabs/sdk/client"`,
	"frontends/mobile/app/screen.tsx":                        `export default 1`,
	"frontends/mobile/tests/rows.test.ts":                    `import { x } from "@/lib/rows"; import f from "../../../packages/app-core/test/rule-fixture"`,
	"frontends/mobile/tests/typed.test.ts":                   `import "../src/lib/typed"`,
	"frontends/mobile/tests/chats.test.tsx":                  `import "../src/lib/chats"; import f from "../../web/src/test/parity/fixtures.json"`,
}

func mobileGraph(src map[string]string) *Graph {
	g := testGraph()
	files := make([]string, 0, len(src))
	for f := range src {
		files = append(files, f)
	}
	g.Mobile = BuildMobileGraph(files, func(p string) (string, bool) { s, ok := src[p]; return s, ok })
	return g
}

func TestMobileSelection(t *testing.T) {
	const (
		rows  = "tests/rows.test.ts"
		chats = "tests/chats.test.tsx"
		typed = "tests/typed.test.ts"
	)
	tests := []struct {
		name     string
		path     string
		selected bool
		full     bool
		tests    []string
	}{
		{"shared rule behind a package export", "packages/app-core/src/helper.ts", true, false, []string{rows}},
		{"shared fixture", "packages/app-core/test/rule-fixture.ts", true, false, []string{rows}},
		{"shared type only: the type-check", "packages/app-core/src/other.ts", true, false, nil},
		{"shared sdk source", "sdk/ts/src/client/reducer.ts", true, false, []string{chats}},
		{"sdk test the app never imports", "sdk/ts/src/client/reducer.test.ts", false, false, nil},
		{"web fixture a native test reads", "frontends/web/src/test/parity/fixtures.json", true, false, []string{chats}},
		{"generated client", "frontends/mobile/src/gen/v1/chat_pb.ts", true, false, []string{chats}},
		{"proto of an imported client", "proto/v1/chat.proto", true, false, []string{chats}},
		{"vendored proto of an imported client", "proto-vendor/controlplane/s/v1/alert.proto", true, false, []string{"tests/alerts.test.ts"}},
		{"mobile-only module", "frontends/mobile/src/lib/rows.ts", true, false, []string{rows}},
		{"screen no test imports: the type-check", "frontends/mobile/app/screen.tsx", true, false, nil},
		{"changed test", "frontends/mobile/tests/typed.test.ts", true, false, []string{typed}},
		{"lockfile", "frontends/mobile/pnpm-lock.yaml", true, true, nil},
		{"manifest", "frontends/mobile/package.json", true, true, nil},
		{"jest config", "frontends/mobile/jest.config.cjs", true, true, nil},
		{"tsconfig", "frontends/mobile/tsconfig.json", true, true, nil},
		{"test setup", "frontends/mobile/tests/setup/expo-fetch.ts", true, true, nil},
		{"shared package manifest", "packages/app-core/package.json", true, true, nil},
		{"node pin", ".nvmrc", true, true, nil},
		{"mobile docs", "frontends/mobile/README.md", false, false, nil},
		{"unrelated go", "internal/leaf/leaf.go", false, false, nil},
		{"unrelated web", "frontends/web/src/lib/leaf.ts", false, false, nil},
		{"unclaimed path fails safe", "unheard/of.bin", true, true, nil},
	}
	g := mobileGraph(mobileSrc)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyIn(g, tc.path).Mobile
			if got.Selected != tc.selected || got.Full != tc.full || (!tc.full && !slices.Equal(got.Tests, tc.tests)) {
				t.Errorf("%s: selected %v full %v tests %v, want %v %v %v", tc.path, got.Selected, got.Full, got.Tests, tc.selected, tc.full, tc.tests)
			}
		})
	}
}

// A mobile-only change must not be "unclaimed": that ran every lane in full.
func TestMobileChangeSelectsNoOtherLane(t *testing.T) {
	pl := classifyIn(mobileGraph(mobileSrc), "frontends/mobile/src/lib/rows.ts")
	if pl.Go.Full || pl.Web.Full || len(pl.Web.Tests) > 0 || pl.Electron.Full || pl.ForgeGen.Full || pl.DocGen.Full || pl.WebBuild.Full {
		t.Errorf("a mobile-only change selected another lane: %+v", pl)
	}
}

func TestMobileUnresolvedSharedImportRunsEverything(t *testing.T) {
	src := map[string]string{}
	for f, s := range mobileSrc {
		src[f] = s
	}
	src["frontends/mobile/src/lib/rows.ts"] = `import "@reliantlabs/app-core/missing"`
	if got := classifyIn(mobileGraph(src), "packages/app-core/src/helper.ts").Mobile; !got.Full {
		t.Errorf("unresolved app-core import: %+v, want the whole lane", got)
	}
}

func TestMobileRunnerSteps(t *testing.T) {
	g := mobileGraph(mobileSrc)
	r := &runner{root: "/repo", slot: []string{"slot", "--"}}
	commands := func(path string) []string {
		var out []string
		for _, s := range r.steps(classifyIn(g, path), laneSet("mobile")) {
			if s.dir != filepath.Join("/repo", "frontends", "mobile") {
				t.Errorf("%s: step %q runs in %s", path, s.name, s.dir)
			}
			out = append(out, strings.Join(s.argv, " "))
		}
		return out
	}
	const tsc = "pnpm exec tsc --noEmit"
	jest := "pnpm exec jest --ci --no-watchman " + mobileTestTimeout
	for path, want := range map[string][]string{
		"frontends/mobile/src/lib/rows.ts": {tsc, jest + " --runTestsByPath tests/rows.test.ts"},
		"frontends/mobile/app/screen.tsx":  {tsc},
		"frontends/mobile/jest.config.cjs": {tsc, "slot -- " + jest},
		"internal/leaf/leaf.go":            nil,
	} {
		if got := commands(path); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
}

// The real tree: every shared import resolves, and the shared rules, the SDK
// client and the web parity fixture all reach native tests.
func TestMobileGraphCoversTheRealApp(t *testing.T) {
	root := filepath.Join("..", "..")
	var files []string
	for _, dir := range []string{"frontends/mobile", "packages/app-core", "sdk/ts/src", "frontends/web/src/test/descriptor-wire-parity"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			rel, err := filepath.Rel(root, p)
			files = append(files, filepath.ToSlash(rel))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	g := BuildMobileGraph(files, func(p string) (string, bool) {
		b, err := os.ReadFile(filepath.Join(root, p))
		return string(b), err == nil
	})
	if len(g.Unresolved) > 0 {
		t.Errorf("shared imports the planner cannot follow: %v", g.Unresolved)
	}
	for _, f := range []string{
		"packages/app-core/src/turn-work.ts",
		"packages/app-core/test/turn-work-fixture.ts",
		"sdk/ts/src/client/chat-reducer.ts",
		"frontends/web/src/test/descriptor-wire-parity/fixtures.json",
		"frontends/mobile/src/gen/reliant/v1/chat_pb.ts",
	} {
		if len(g.Reach[f]) == 0 {
			t.Errorf("no native test reaches %s", f)
		}
	}
}
