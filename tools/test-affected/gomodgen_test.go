// Copyright (c) 2025 Reliant Labs
package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// gomodBase is a go.mod as the generate lanes see it: the generators compile
// yaml (yaml-bindings), protobuf (the tool block), cobra (the docs generator
// tools/docgen/cli) and forge; nothing compiles cron.
const gomodBase = `module ` + mod + `

go 1.27.0

toolchain go1.27.4

require (
	github.com/reliant-labs/forge v1.0.0
	github.com/robfig/cron/v3 v3.0.1
	github.com/spf13/cobra v1.8.0
	google.golang.org/protobuf v1.36.0
	gopkg.in/yaml.v3 v3.0.1
)

require golang.org/x/sync v0.9.0 // indirect

tool google.golang.org/protobuf/cmd/protoc-gen-go
`

func bumped(old, new string) []byte { return []byte(strings.Replace(gomodBase, old, new, 1)) }

func TestGoModMoves(t *testing.T) {
	cases := []struct {
		name      string
		old, cur  []byte
		moved     []string
		everyHas  string // "" when the moves decide
		judgeable bool
	}{
		{name: "go.sum only", judgeable: true},
		{name: "bump", old: []byte(gomodBase), cur: bumped("cron/v3 v3.0.1", "cron/v3 v3.0.2"), moved: []string{"github.com/robfig/cron/v3"}, judgeable: true},
		{name: "added require", old: []byte(gomodBase), cur: bumped("\tgopkg.in/yaml.v3", "\tgolang.org/x/text v0.20.0\n\tgopkg.in/yaml.v3"), moved: []string{"golang.org/x/text"}, judgeable: true},
		{name: "indirect flip is no move", old: []byte(gomodBase), cur: bumped("x/sync v0.9.0 // indirect", "x/sync v0.9.0"), judgeable: true},
		{name: "forge pin", old: []byte(gomodBase), cur: bumped("forge v1.0.0", "forge v1.1.0"), moved: []string{"github.com/reliant-labs/forge"}, everyHas: "the forge pin moved (github.com/reliant-labs/forge)"},
		{name: "this repo's sdk", old: []byte(gomodBase), cur: bumped("\tgopkg.in/yaml.v3", "\tgithub.com/reliant-labs/reliant/sdk/go v0.0.1\n\tgopkg.in/yaml.v3"), moved: []string{"github.com/reliant-labs/reliant/sdk/go"}, everyHas: "sdk/go"},
		{name: "go directive", old: []byte(gomodBase), cur: bumped("go 1.27.0", "go 1.28.0"), everyHas: "changes more than its require lines (go 1.28.0)"},
		{name: "toolchain", old: []byte(gomodBase), cur: bumped("toolchain go1.27.4", "toolchain go1.27.5"), everyHas: "(toolchain go1.27.5)"},
		{name: "tool block", old: []byte(gomodBase), cur: []byte(gomodBase + "tool github.com/bufbuild/buf/cmd/buf\n"), everyHas: "(tool github.com/bufbuild/buf/cmd/buf)"},
		{name: "replace", old: []byte(gomodBase), cur: []byte(gomodBase + "replace gopkg.in/yaml.v3 => ../yaml\n"), everyHas: "(replace gopkg.in/yaml.v3 => ../yaml)"},
		{name: "exclude", old: []byte(gomodBase), cur: []byte(gomodBase + "exclude gopkg.in/yaml.v3 v3.0.0\n"), everyHas: "(exclude gopkg.in/yaml.v3 v3.0.0)"},
		{name: "retract", old: []byte(gomodBase), cur: []byte(gomodBase + "retract v0.1.0\n"), everyHas: "(retract v0.1.0)"},
		{name: "unparseable", old: []byte(gomodBase), cur: []byte(gomodBase + "require (\n"), everyHas: "cannot parse go.mod"},
		{name: "deleted", old: []byte(gomodBase), everyHas: "added or deleted"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			moved, every := goModMoves(tc.old, tc.cur)
			if tc.judgeable != (every == "") || (tc.everyHas != "" && !strings.Contains(every, tc.everyHas)) {
				t.Fatalf("every = %q, want one containing %q", every, tc.everyHas)
			}
			if !slices.Equal(moved, tc.moved) {
				t.Fatalf("moved = %v, want %v", moved, tc.moved)
			}
		})
	}
}

// fakeProbe answers tidy with tidyErr and lists, for each generator in
// compiles, a package of each module it compiles; a generator not in compiles
// is not listed.
func fakeProbe(tidyErr error, compiles map[string][]string) goModProbe {
	return goModProbe{
		tidy: func(context.Context) error { return tidyErr },
		deps: func(_ context.Context, pkgs []string) ([]depPkg, error) {
			var out []depPkg
			for _, p := range pkgs {
				if _, ok := compiles[p]; !ok {
					continue // a package go list does not find
				}
				root := depPkg{ImportPath: p}
				for _, m := range compiles[p] {
					root.Deps = append(root.Deps, m+"/pkg")
					out = append(out, depPkg{ImportPath: m + "/pkg", Module: &struct{ Path string }{m}})
				}
				out = append(out, root)
			}
			return out, nil
		},
	}
}

// gomodCompiles is what each generator of gomodBase's world compiles.
var gomodCompiles = map[string][]string{
	"google.golang.org/protobuf/cmd/protoc-gen-go":               {"google.golang.org/protobuf"},
	mod + "/internal/workflow/yaml/cmd/yamlbindingsgen":          {"gopkg.in/yaml.v3"},
	mod + "/internal/llm/tools/cmd/toolconfiggen":                {"gopkg.in/yaml.v3"},
	mod + "/internal/integrations/manifest/schema/cmd/schemagen": nil,
	mod + "/tools/integrationgen":                                nil,
	mod + "/tools/sdkalias":                                      nil,
	mod + "/tools/docgen/cli":                                    {"github.com/spf13/cobra", "github.com/reliant-labs/forge"},
}

func goModPlan(t *testing.T, old, cur []byte, probe goModProbe) *Plan {
	t.Helper()
	g := testGraph()
	g.GoModGen = judgeGoMod(context.Background(), old, cur, g, probe)
	if old == nil && cur == nil {
		return classifyIn(g, "go.sum")
	}
	return classifyIn(g, "go.mod", "go.sum")
}

func TestGoModSelectsTheCodegenLanesOnlyWhenAGeneratorCompilesWhatMoved(t *testing.T) {
	probe := fakeProbe(nil, gomodCompiles)
	cases := []struct {
		name       string
		old, cur   []byte
		probe      goModProbe
		forge      string // a reason the forge-generate lane must give, "" for not run
		hooksOnly  []string
		docs       string // likewise for docs-generate
		noteSaysNo string
	}{
		{name: "bump outside every closure", old: []byte(gomodBase), cur: bumped("cron/v3 v3.0.1", "cron/v3 v3.0.2"), probe: probe,
			noteSaysNo: "forge-generate and docs-generate not run: no generator of either compiles a module that moved (github.com/robfig/cron/v3)"},
		{name: "go.sum only, tidy", probe: probe, noteSaysNo: "forge-generate and docs-generate not run: no required version moved"},
		{name: "indirect flip only", old: []byte(gomodBase), cur: bumped("x/sync v0.9.0 // indirect", "x/sync v0.9.0"), probe: probe,
			noteSaysNo: "no required version moved"},
		{name: "bump a hook compiles", old: []byte(gomodBase), cur: bumped("yaml.v3 v3.0.1", "yaml.v3 v3.0.2"), probe: probe,
			forge: "go.mod: moves gopkg.in/yaml.v3 (compiled by the forge.yaml generate hook tool-catalog)", hooksOnly: []string{"tool-catalog", "yaml-bindings"},
			noteSaysNo: "docs-generate not run"},
		{name: "bump the tool block compiles", old: []byte(gomodBase), cur: bumped("protobuf v1.36.0", "protobuf v1.36.1"), probe: probe,
			forge: "go.mod: moves google.golang.org/protobuf (compiled by go.mod's tool block: buf and the protoc plugins)"},
		{name: "bump a docs generator compiles", old: []byte(gomodBase), cur: bumped("cobra v1.8.0", "cobra v1.8.1"), probe: probe,
			docs: "go.mod: moves github.com/spf13/cobra (compiled by the docs generator tools/docgen/cli)", noteSaysNo: "forge-generate not run"},
		{name: "forge pin", old: []byte(gomodBase), cur: bumped("forge v1.0.0", "forge v1.1.0"), probe: probe,
			forge: "the forge pin moved (github.com/reliant-labs/forge)", docs: "the forge pin moved (github.com/reliant-labs/forge)"},
		{name: "go directive", old: []byte(gomodBase), cur: bumped("go 1.27.0", "go 1.28.0"), probe: probe,
			forge: "changes more than its require lines", docs: "changes more than its require lines"},
		{name: "untidy", old: []byte(gomodBase), cur: bumped("cron/v3 v3.0.1", "cron/v3 v3.0.2"), probe: fakeProbe(errors.New("exit status 1: it would change them"), gomodCompiles),
			forge: "go mod tidy -diff does not pass", docs: "go mod tidy -diff does not pass"},
		{name: "go.sum only, untidy", probe: fakeProbe(errors.New("exit status 1"), gomodCompiles),
			forge: "go mod tidy -diff does not pass", docs: "go mod tidy -diff does not pass"},
		{name: "closure unreadable", old: []byte(gomodBase), cur: bumped("cron/v3 v3.0.1", "cron/v3 v3.0.2"),
			probe: goModProbe{tidy: probe.tidy, deps: func(context.Context, []string) ([]depPkg, error) { return nil, errors.New("go list failed") }},
			forge: "cannot list what the generators compile (go list failed)", docs: "cannot list what the generators compile"},
		{name: "a generator missing from the list", old: []byte(gomodBase), cur: bumped("cron/v3 v3.0.1", "cron/v3 v3.0.2"),
			probe: fakeProbe(nil, map[string][]string{"google.golang.org/protobuf/cmd/protoc-gen-go": nil}),
			forge: "go list did not list", docs: "go list did not list"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pl := goModPlan(t, tc.old, tc.cur, tc.probe)
			for _, l := range []struct {
				name string
				lf   LaneFull
				want string
			}{{"forge-generate", pl.ForgeGen.LaneFull, tc.forge}, {"docs-generate", pl.DocGen.LaneFull, tc.docs}} {
				if l.lf.Full != (l.want != "") {
					t.Fatalf("%s full = %v (%q), want %v", l.name, l.lf.Full, l.lf.Reasons, l.want != "")
				}
				if l.want != "" && !slices.ContainsFunc(l.lf.Reasons, func(r string) bool { return strings.Contains(r, l.want) }) {
					t.Fatalf("%s reasons %q do not say %q", l.name, l.lf.Reasons, l.want)
				}
			}
			if pl.ForgeGen.HooksOnly != (tc.hooksOnly != nil) || !slices.Equal(pl.ForgeGen.Hooks, tc.hooksOnly) {
				t.Fatalf("hooks only = %v %v, want %v", pl.ForgeGen.HooksOnly, pl.ForgeGen.Hooks, tc.hooksOnly)
			}
			// go.mod and go.sum are one change: the first in the diff says
			// what was not run; go.sum beside go.mod adds no reason of its own.
			judged := pl.Files[0]
			if tc.noteSaysNo != "" && !strings.Contains(judged.Note, tc.noteSaysNo) {
				t.Errorf("%s: note %q does not say %q", judged.Path, judged.Note, tc.noteSaysNo)
			}
			if len(pl.Files) == 2 {
				if !strings.Contains(pl.Files[1].Note, "codegen lanes: judged with go.mod") {
					t.Errorf("go.sum's note %q does not say it was judged with go.mod", pl.Files[1].Note)
				}
				for _, r := range append(pl.ForgeGen.Reasons, pl.DocGen.Reasons...) {
					if strings.HasPrefix(r, "go.sum: ") {
						t.Errorf("go.sum beside go.mod gave a reason of its own: %q", r)
					}
				}
			}
			// The Go lane judges every go.mod change in full, as before.
			if !pl.Go.Full {
				t.Errorf("go.mod must still run the whole Go lane")
			}
		})
	}
}

func TestGoModTransitiveMoveSelectsCodegenLane(t *testing.T) {
	probe := fakeProbe(nil, gomodCompiles)
	deps := probe.deps
	probe.deps = func(ctx context.Context, pkgs []string) ([]depPkg, error) {
		list, err := deps(ctx, pkgs)
		for i := range list {
			if !slices.Contains(pkgs, list[i].ImportPath) || len(list[i].Deps) == 0 {
				continue
			}
			// Only the intermediate package names the moved module.
			intermediate := depPkg{ImportPath: list[i].ImportPath + "/intermediate", Deps: list[i].Deps}
			list[i].Deps = []string{intermediate.ImportPath}
			list = append(list, intermediate)
		}
		return list, err
	}
	for _, tc := range []struct {
		old, new    string
		forge, docs bool
	}{
		{"yaml.v3 v3.0.1", "yaml.v3 v3.0.2", true, false},
		{"protobuf v1.36.0", "protobuf v1.36.1", true, false},
		{"cobra v1.8.0", "cobra v1.8.1", false, true},
	} {
		t.Run(tc.old, func(t *testing.T) {
			pl := goModPlan(t, []byte(gomodBase), bumped(tc.old, tc.new), probe)
			if pl.ForgeGen.Full != tc.forge || pl.DocGen.Full != tc.docs {
				t.Fatalf("transitive move: forge=%v docs=%v, want forge=%v docs=%v", pl.ForgeGen.Full, pl.DocGen.Full, tc.forge, tc.docs)
			}
		})
	}
}

func TestGoModIncompleteClosureRunsBothCodegenLanes(t *testing.T) {
	for _, root := range []bool{false, true} {
		for _, depsError := range []bool{false, true} {
			probe := fakeProbe(nil, gomodCompiles)
			deps := probe.deps
			probe.deps = func(ctx context.Context, pkgs []string) ([]depPkg, error) {
				list, err := deps(ctx, pkgs)
				i := 0 // a transitive dependency, not a generator root
				if root {
					i = len(list) - 1
				}
				if depsError {
					list[i].DepsErrors = []struct{ Err string }{{"unresolved dependency"}}
				} else {
					list[i].Error = &struct{ Err string }{"package failed to load"}
				}
				return list, err
			}
			pl := goModPlan(t, []byte(gomodBase), bumped("cron/v3 v3.0.1", "cron/v3 v3.0.2"), probe)
			if !pl.ForgeGen.Full || pl.ForgeGen.HooksOnly || !pl.DocGen.Full {
				t.Fatalf("root=%v depsError=%v: incomplete closure must run both full codegen lanes", root, depsError)
			}
			for _, reasons := range [][]string{pl.ForgeGen.Reasons, pl.DocGen.Reasons} {
				if !slices.ContainsFunc(reasons, func(r string) bool {
					return strings.Contains(r, "cannot list what the generators compile")
				}) {
					t.Fatalf("incomplete closure reason missing: %q", reasons)
				}
			}
		}
	}
}

// A hook-only move still runs the whole forge generate when something forge
// itself reads changed beside it.
func TestGoModHookMoveBesideAForgeInputRunsAllOfForgeGenerate(t *testing.T) {
	g := testGraph()
	g.GoModGen = judgeGoMod(context.Background(), []byte(gomodBase), bumped("yaml.v3 v3.0.1", "yaml.v3 v3.0.2"), g, fakeProbe(nil, gomodCompiles))
	pl := classifyIn(g, "go.mod", "proto/reliant/v1/chat.proto")
	if !pl.ForgeGen.Full || pl.ForgeGen.HooksOnly {
		t.Fatalf("want the whole forge generate, got full=%v hooksOnly=%v", pl.ForgeGen.Full, pl.ForgeGen.HooksOnly)
	}
}

// Without a judgement (the planner did not run, or a what-if list) go.mod and
// go.sum run both codegen lanes, as every file they read does.
func TestGoModWithoutAJudgementRunsBothCodegenLanes(t *testing.T) {
	for _, gm := range []*GoModGen{nil, {Every: "a what-if file list has no contents to compare"}} {
		g := testGraph()
		g.GoModGen = gm
		pl := classifyIn(g, "go.sum")
		if !pl.ForgeGen.Full || !pl.DocGen.Full {
			t.Fatalf("GoModGen %+v: forge-generate %v, docs-generate %v; want both", gm, pl.ForgeGen.Full, pl.DocGen.Full)
		}
	}
	pl := Classify([]Change{{Path: "go.mod"}}, func() *Graph {
		g := testGraph()
		g.GoModGen = planGoModGen(context.Background(), "", "", []Change{{Path: "go.mod"}}, true, g, goModProbe{})
		return g
	}())
	if !slices.ContainsFunc(pl.ForgeGen.Reasons, func(r string) bool { return strings.Contains(r, "what-if") }) {
		t.Fatalf("a what-if plan must say why: %q", pl.ForgeGen.Reasons)
	}
}
