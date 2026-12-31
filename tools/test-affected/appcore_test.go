// Copyright (c) 2025 Reliant Labs
package main

import (
	"slices"
	"testing"
)

func TestAppCoreWebReach(t *testing.T) {
	src := map[string]string{
		"packages/app-core/package.json":       `{"exports":{".":"./src/index.ts","./other":"./src/other.ts"}}`,
		"packages/app-core/src/index.ts":       `export * from "./comparator"`,
		"packages/app-core/src/comparator.ts":  `export const compare = () => 0`,
		"packages/app-core/src/other.ts":       `export const other = 1`,
		"frontends/web/src/comparator.test.ts": `import {compare} from "@reliantlabs/app-core"`,
		"frontends/web/src/other.test.ts":      `import {other} from "@reliantlabs/app-core/other"`,
		"frontends/web/src/unrelated.test.ts":  `export {}`,
	}
	graph := func() *Graph {
		files := make([]string, 0, len(src))
		for f := range src {
			files = append(files, f)
		}
		g := testGraph()
		g.Web = BuildWebGraph(files, func(p string) (string, bool) { s, ok := src[p]; return s, ok })
		return g
	}
	p := classifyIn(graph(), "packages/app-core/src/comparator.ts")
	if p.Web.Full || !slices.Contains(p.Web.Tests, "src/comparator.test.ts") || slices.Contains(p.Web.Tests, "src/unrelated.test.ts") || slices.Contains(p.Web.Tests, "src/other.test.ts") {
		t.Fatalf("unexpected selection: %+v", p.Web)
	}
	if p := classifyIn(graph(), "packages/app-core/package.json"); !p.Web.Full {
		t.Fatalf("package config must run full web: %+v", p.Web)
	}
	src["frontends/web/src/other.test.ts"] = `import "@reliantlabs/app-core/unknown"`
	if p := classifyIn(graph(), "packages/app-core/src/comparator.ts"); !p.Web.Full {
		t.Fatalf("unknown export must run full web: %+v", p.Web)
	}
	src["packages/app-core/package.json"] = `{"exports":{".":{"import":"./src/index.ts"}}}`
	if p := classifyIn(graph(), "packages/app-core/src/comparator.ts"); !p.Web.Full {
		t.Fatalf("conditional exports must run full web: %+v", p.Web)
	}
}
