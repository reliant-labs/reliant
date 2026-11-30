// Copyright (c) 2025 Reliant Labs
package main

// go.mod and go.sum are inputs of both codegen lanes: `forge generate` runs
// go.mod's buf and protoc plugins (its tool block), its generate hooks compile
// their generators against go.mod's versions, and it ends with `go mod tidy`;
// the docs generators compile against go.mod too. But most go.mod changes are
// a dependency bump that no generator compiles, and each one ran the whole
// `task generate:check` (237 CPU-seconds, ~3 minutes on an idle host, over 5
// under the pipeline's load) to find nothing. GoModGen says, for the diff's
// go.mod and go.sum, which generators can write anything different.
//
// The rule is control-plane's scripts/pr/check.sh gomod_gen_unreached
// (control-plane#4290), which applies it to the pipeline's generate check.
// A go.mod/go.sum change selects a codegen lane unless ALL of:
//   - no reliant-labs module's require moved (forge's pin is the forge that
//     generates; this repository's sdk/go is read by the sdk-aliases hook);
//   - nothing but require lines changed (go, toolchain, tool, replace,
//     exclude, retract, godebug, ignore and the module line are all
//     unchanged);
//   - go.mod and go.sum are tidy (forge generate ends with go mod tidy, which
//     would rewrite them);
//   - no module whose required version moved is compiled by the lane's
//     generators: for forge-generate, go.mod's tool packages and each
//     forgeHookGenerators program; for docs-generate, each tools/docgen
//     program.
// Anything it cannot read or run selects the lane (fail-safe). An
// `// indirect` flip alone is not a version move; tidiness catches a wrong
// one. A go.sum change with go.mod unchanged moves no version: the tidiness
// check alone judges it.
//
// Classify stays a pure function: planGoModGen does the reading and running,
// and Classify reads the result from Graph.GoModGen.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/modfile"
)

// genTool is the Compiles key of go.mod's tool block: buf and the protoc
// plugins that forge generate and the proto hooks run.
const genTool = "tool"

// reliantLabsModules prefixes the modules a move of which every generator may
// see: forge (the forge generate that runs is the one go.mod and forge.yaml
// pin) and this repository's own nested modules (the sdk-aliases hook reads
// sdk/go's source at run time; it compiles none of it).
const reliantLabsModules = "github.com/reliant-labs/"

// GoModGen is the diff's go.mod/go.sum change as the codegen lanes judge it,
// set when either file changed.
type GoModGen struct {
	// Every is why every generator may see the change, or why it could not be
	// told: both codegen lanes run for it. Empty when Moved and Compiles
	// decide.
	Every string
	// Moved are the modules whose required version moved (added, dropped or
	// bumped), sorted.
	Moved []string
	// Compiles maps each generator (genTool, a forgeHookGenerators directory
	// or a tools/docgen package directory) to the modules its build
	// compiles. Nil when Moved is empty: nothing to look up.
	Compiles map[string]map[string]bool
}

func isGoModFile(p string) bool { return p == "go.mod" || p == "go.sum" }

// goModMoves compares go.mod at base and in the tree (nil when the diff does
// not change it) and returns the modules whose required version moved, or why
// every generator may see the change.
func goModMoves(old, cur []byte) (moved []string, every string) {
	if old == nil && cur == nil {
		return nil, ""
	}
	if old == nil || cur == nil {
		return nil, "go.mod is added or deleted"
	}
	req := func(b []byte) (map[string]bool, error) {
		f, err := modfile.Parse("go.mod", b, nil)
		if err != nil {
			return nil, err
		}
		set := map[string]bool{}
		for _, r := range f.Require {
			set[r.Mod.Path+" "+r.Mod.Version] = true
		}
		return set, nil
	}
	a, err := req(old)
	if err != nil {
		return nil, "cannot parse go.mod at base (" + firstLine(err.Error()) + ")"
	}
	b, err := req(cur)
	if err != nil {
		return nil, "cannot parse go.mod (" + firstLine(err.Error()) + ")"
	}
	// Every directive but require is the same text in both, comments too.
	removed, added := multisetDiff(nonRequireLines(old), nonRequireLines(cur))
	if d := append(added, removed...); len(d) > 0 {
		return nil, "changes more than its require lines (" + modLineText(d[0]) + ")"
	}
	set := map[string]bool{}
	for _, s := range []struct{ x, y map[string]bool }{{a, b}, {b, a}} {
		for mv := range s.x {
			if !s.y[mv] {
				set[strings.Fields(mv)[0]] = true
			}
		}
	}
	moved = slices.Sorted(maps.Keys(set))
	for _, m := range moved {
		switch {
		case slices.Contains(forgeModules, m):
			return moved, "the forge pin moved (" + m + "): forge generate is that forge"
		case strings.HasPrefix(m, reliantLabsModules):
			return moved, m + "'s require moved: a reliant-labs module (the sdk-aliases hook reads this repository's sdk/go)"
		}
	}
	return moved, ""
}

// nonRequireLines are goModLines without the require lines.
func nonRequireLines(b []byte) []string {
	var out []string
	for _, l := range goModLines(b) {
		block, line, _ := strings.Cut(l, "\x00")
		if block == "require" || (block == "" && strings.HasPrefix(line, "require ")) {
			continue
		}
		out = append(out, l)
	}
	return out
}

// genRoot is one generator whose build the closure lookup lists.
type genRoot struct {
	key string // the Compiles key
	pkg string // its import path
}

// generatorRoots are the generators a go.mod move can reach: go.mod's tool
// packages, each forge.yaml hook generator, and each docs generator.
func generatorRoots(g *Graph, curMod []byte) ([]genRoot, error) {
	f, err := modfile.Parse("go.mod", curMod, nil)
	if err != nil {
		return nil, err
	}
	var roots []genRoot
	for _, t := range f.Tool {
		roots = append(roots, genRoot{genTool, t.Path})
	}
	for _, dir := range forgeHookGenerators {
		roots = append(roots, genRoot{dir, g.Module + "/" + dir})
	}
	for _, dir := range sortedKeys(g.DirPkg) {
		if strings.HasPrefix(dir+"/", docGenDir) {
			roots = append(roots, genRoot{dir, g.DirPkg[dir]})
		}
	}
	return roots, nil
}

// depPkg is one package of `go list -deps`.
type depPkg struct {
	ImportPath string
	Module     *struct{ Path string }
	Deps       []string
	Error      *struct{ Err string }
	DepsErrors []struct{ Err string }
}

// generatorModules maps each root's key to the modules its build compiles,
// from the `go list -deps` of every root. A root the list lacks, or any
// package that failed to load, is an error.
func generatorModules(roots []genRoot, list []depPkg) (map[string]map[string]bool, error) {
	modOf := map[string]string{}
	byPath := map[string]depPkg{}
	for _, p := range list {
		if p.Error != nil {
			return nil, fmt.Errorf("%s: %s", p.ImportPath, firstLine(p.Error.Err))
		}
		if len(p.DepsErrors) > 0 {
			return nil, fmt.Errorf("%s: dependency error: %s", p.ImportPath, firstLine(p.DepsErrors[0].Err))
		}
		byPath[p.ImportPath] = p
		if p.Module != nil {
			modOf[p.ImportPath] = p.Module.Path
		}
	}
	out := map[string]map[string]bool{}
	for _, r := range roots {
		p, ok := byPath[r.pkg]
		if !ok {
			return nil, fmt.Errorf("go list did not list %s", r.pkg)
		}
		set := out[r.key]
		if set == nil {
			set = map[string]bool{}
			out[r.key] = set
		}
		// Walk each root separately: the combined list also contains packages
		// reachable only from other generators.
		seen := map[string]bool{}
		pending := []string{p.ImportPath}
		for len(pending) > 0 {
			d := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			if seen[d] {
				continue
			}
			seen[d] = true
			dep, ok := byPath[d]
			if !ok {
				return nil, fmt.Errorf("go list did not list %s", d)
			}
			if m := modOf[d]; m != "" {
				set[m] = true
			}
			pending = append(pending, dep.Deps...)
		}
	}
	return out, nil
}

// goModProbe runs what planGoModGen needs from the go command; the tests
// fake it.
type goModProbe struct {
	// tidy fails when go.mod or go.sum is not tidy (or tidiness cannot be
	// told).
	tidy func(ctx context.Context) error
	// deps lists the packages and every dependency of pkgs.
	deps func(ctx context.Context, pkgs []string) ([]depPkg, error)
}

// goProbe is goModProbe running the go command in root.
func goProbe(root string) goModProbe {
	run := func(ctx context.Context, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "go", args...)
		cmd.Dir = root
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			if s := strings.TrimSpace(stderr.String()); s != "" {
				return out, fmt.Errorf("%w: %s", err, firstLine(s))
			}
			if len(out) > 0 {
				return out, fmt.Errorf("%w: it would change them", err)
			}
		}
		return out, err
	}
	return goModProbe{
		tidy: func(ctx context.Context) error {
			_, err := run(ctx, "mod", "tidy", "-diff")
			return err
		},
		deps: func(ctx context.Context, pkgs []string) ([]depPkg, error) {
			out, err := run(ctx, append([]string{"list", "-deps", "-json=ImportPath,Module,Deps,Error,DepsErrors"}, pkgs...)...)
			if err != nil {
				return nil, err
			}
			var list []depPkg
			dec := json.NewDecoder(bytes.NewReader(out))
			for {
				var p depPkg
				if err := dec.Decode(&p); errors.Is(err, io.EOF) {
					return list, nil
				} else if err != nil {
					return nil, err
				}
				list = append(list, p)
			}
		},
	}
}

// planGoModGen is the GoModGen of the diff, or nil when neither go.mod nor
// go.sum changed.
func planGoModGen(ctx context.Context, root, base string, changes []Change, whatIf bool, g *Graph, probe goModProbe) *GoModGen {
	if !slices.ContainsFunc(changes, func(c Change) bool { return isGoModFile(c.Path) }) {
		return nil
	}
	if whatIf {
		return &GoModGen{Every: "a what-if file list has no contents to compare"}
	}
	old, cur, err := pinFileContents(ctx, root, base, changes)
	if err != nil {
		return &GoModGen{Every: "cannot read go.mod and go.sum at both revisions (" + firstLine(err.Error()) + ")"}
	}
	return judgeGoMod(ctx, old["go.mod"], cur["go.mod"], g, probe)
}

// judgeGoMod is planGoModGen after the reading: go.mod at base and in the
// tree (both nil when only go.sum changed).
func judgeGoMod(ctx context.Context, old, cur []byte, g *Graph, probe goModProbe) *GoModGen {
	moved, every := goModMoves(old, cur)
	if every != "" {
		return &GoModGen{Every: every, Moved: moved}
	}
	tctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := probe.tidy(tctx); err != nil {
		return &GoModGen{Every: "go mod tidy -diff does not pass (" + firstLine(err.Error()) + "): forge generate ends with go mod tidy", Moved: moved}
	}
	gm := &GoModGen{Moved: moved}
	if len(moved) == 0 {
		return gm
	}
	roots, err := generatorRoots(g, cur)
	if err != nil {
		return &GoModGen{Every: "cannot read go.mod's tool block (" + firstLine(err.Error()) + ")", Moved: moved}
	}
	var pkgs []string
	for _, r := range roots {
		if !slices.Contains(pkgs, r.pkg) {
			pkgs = append(pkgs, r.pkg)
		}
	}
	lctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	list, err := probe.deps(lctx, pkgs)
	if err == nil {
		gm.Compiles, err = generatorModules(roots, list)
	}
	if err != nil {
		return &GoModGen{Every: "cannot list what the generators compile (" + firstLine(err.Error()) + ")", Moved: moved}
	}
	return gm
}

// attributeGoMod records what a go.mod or go.sum change selects in the
// codegen lanes. Without a GoModGen (the planner could not judge, or a test
// graph) both lanes run, as for any file they read. go.mod and go.sum are
// judged as one change, under go.mod's name when the diff changes it.
func (c *classifier) attributeGoMod(ch Change, rep *FileReport) {
	if ch.Path == "go.sum" && c.goModInDiff {
		note := "codegen lanes: judged with go.mod"
		if rep.Note != "" {
			note = rep.Note + "; " + note
		}
		rep.Note = note
		return
	}
	gm := c.g.GoModGen
	if gm == nil || gm.Every != "" {
		forgeWhy, docsWhy := "forge generate reads or writes it", "the docs generators build against it"
		if gm != nil {
			forgeWhy, docsWhy = gm.Every, gm.Every
		}
		rep.Rules = append(rep.Rules, "forge-input", "docgen-input")
		c.full[laneForgeGen] = append(c.full[laneForgeGen], ch.Path+": "+forgeWhy)
		c.full[laneDocGen] = append(c.full[laneDocGen], ch.Path+": "+docsWhy)
		return
	}
	var forge bool
	var docGens []string
	docHit := map[string]bool{}
	for _, gen := range sortedKeys(gm.Compiles) {
		var hit []string
		for _, m := range gm.Moved {
			if gm.Compiles[gen][m] {
				hit = append(hit, m)
			}
		}
		if len(hit) == 0 {
			continue
		}
		moves := ch.Path + ": moves " + moduleList(hit)
		switch hook := forgeHookOf[gen]; {
		case gen == genTool:
			forge = true
			c.full[laneForgeGen] = append(c.full[laneForgeGen], moves+" (compiled by go.mod's tool block: buf and the protoc plugins)")
		case hook != "":
			// One reason per hook: the merge gate can run just those
			// (ForgeGenPlan.HooksOnly), as for a hook generator's own code.
			forge = true
			why := moves + " (compiled by the forge.yaml generate hook " + hook + ")"
			c.full[laneForgeGen] = append(c.full[laneForgeGen], why)
			c.hookWhy[why] = true
			c.hooks[hook] = true
		default:
			docGens = append(docGens, gen)
			for _, m := range hit {
				docHit[m] = true
			}
		}
	}
	docs := len(docGens) > 0
	if docs {
		gens := "the docs generator " + docGens[0]
		if len(docGens) > 1 {
			gens = "the docs generators " + moduleList(docGens)
		}
		c.full[laneDocGen] = append(c.full[laneDocGen], ch.Path+": moves "+moduleList(sortedKeys(docHit))+" (compiled by "+gens+")")
	}
	if forge {
		rep.Rules = append(rep.Rules, "forge-input")
	}
	if docs {
		rep.Rules = append(rep.Rules, "docgen-input")
	}
	if forge && docs {
		return
	}
	var lanes []string
	if !forge {
		lanes = append(lanes, string(laneForgeGen))
	}
	if !docs {
		lanes = append(lanes, string(laneDocGen))
	}
	what := "no required version moved"
	if len(gm.Moved) > 0 {
		of := "it"
		if len(lanes) > 1 {
			of = "either"
		}
		what = "no generator of " + of + " compiles a module that moved (" + moduleList(gm.Moved) + ")"
	}
	note := strings.Join(lanes, " and ") + " not run: " + what + "; go.mod and go.sum are tidy, and the reliant-labs pins and every other directive are unchanged"
	if rep.Note != "" {
		note = rep.Note + "; " + note
	}
	rep.Note = note
}

// moduleList names at most three modules, then how many more.
func moduleList(ms []string) string {
	if len(ms) <= 3 {
		return strings.Join(ms, ", ")
	}
	return strings.Join(ms[:3], ", ") + fmt.Sprintf(" and %d more", len(ms)-3)
}
