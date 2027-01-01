// Copyright (c) 2025 Reliant Labs
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type listPkg struct {
	ImportPath      string
	Dir             string
	ForTest         string
	GoFiles         []string
	TestGoFiles     []string
	XTestGoFiles    []string
	IgnoredGoFiles  []string
	EmbedFiles      []string
	TestEmbedFiles  []string
	XTestEmbedFiles []string
	EmbedPatterns   []string
	Deps            []string
	Imports         []string
	TestImports     []string
	XTestImports    []string
}

const listFields = "ImportPath,Dir,ForTest,GoFiles,TestGoFiles,XTestGoFiles,IgnoredGoFiles,EmbedFiles,TestEmbedFiles,XTestEmbedFiles,EmbedPatterns,Deps,Imports,TestImports,XTestImports"

func goList(ctx context.Context, root string) ([]listPkg, error) {
	args := []string{"list", "-e", "-test", "-json=" + listFields, "./..."}
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go %s: %w\n%s", strings.Join(args, " "), err, tail(stderr.String(), 20))
	}
	return decodeList(out)
}

func decodeList(out []byte) ([]listPkg, error) {
	dec := json.NewDecoder(bytes.NewReader(out))
	var pkgs []listPkg
	for {
		var p listPkg
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("decode go list: %w", err)
		}
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

var variantSuffix = regexp.MustCompile(` \[.*\]$`)

// base strips go list's test-variant decoration: "p [p.test]" and "p_test
// [p.test]" are both parts of p's test binary.
func base(importPath string) string {
	s := variantSuffix.ReplaceAllString(importPath, "")
	return strings.TrimSuffix(s, "_test")
}

// FileKind says what a Go file is to the package that owns it.
type FileKind int

const (
	// KindCode is non-test Go source built by default.
	KindCode FileKind = iota
	// KindTest is a _test.go file built by default.
	KindTest
	// KindIgnored is Go source the default test lane does not build: a build
	// tag (e2e, live, replayfixtures...) or another OS.
	KindIgnored
)

// FileInfo is a Go or embedded file's owner.
type FileInfo struct {
	Pkg      string
	Kind     FileKind
	Embedded bool
}

// Graph is everything Classify needs to know about the module. LoadGraph builds
// it from `go list`; the table tests build it by hand.
type Graph struct {
	Module string
	// DirPkg maps a repo-relative directory (".") to its package.
	DirPkg map[string]string
	// Files maps a repo-relative path to its owner: Go files and embedded files.
	Files map[string]FileInfo
	// HasEmbed marks packages with any //go:embed directive.
	HasEmbed map[string]bool
	// TestDeps[P] is the set of module packages P's test binary contains (P
	// included), and the forge packages it contains (isForgePkg: a forge
	// pin move selects by them, forgepin.go). A package with no tests has no
	// entry.
	TestDeps map[string]map[string]bool
	// BuildDeps[P] is the same for P itself, for every package (tests or not):
	// the packages `go build` of P compiles.
	BuildDeps map[string]map[string]bool
	// DirectImports[P] is the module (and forge) packages P's own files, test
	// files and external test files import by name: one hop, not the
	// closure. The merge tier's -reach direct selects by it.
	DirectImports map[string]map[string]bool
	// Readers[P] is the repo paths P's Go sources name: what its tests may read.
	Readers map[string][]string
	// Walkers read every Go file of the module (a tree-wide guard test).
	Walkers map[string]bool
	// WalkerRun[P] is the -run pattern of the tests P's walking files
	// declare (walkerRun), absent when one of them declares none: a walker
	// selected only because it walks runs those tests, not its whole suite.
	WalkerRun map[string]string
	// DBTests are the packages whose test files use the DB test helpers.
	DBTests map[string]bool
	// Web is the import graph of frontends/web/ (nil when frontends/web/ is absent).
	Web *WebGraph
	// Mobile is what the native app and its Jest tests import (mobilegraph.go).
	Mobile *MobileGraph
	// ElectronText holds the source of electron tests that name files outside
	// electron/src (repo-relative path -> text).
	ElectronText map[string]string
	// ForgePin is the diff's forge pin move (forgepin.go), when go.mod or
	// go.sum changed: plan reads it, since it is the diff's and not the
	// module's, but Classify reads it here, beside the graph it selects in.
	ForgePin *ForgePin
	// GoModGen is the diff's go.mod/go.sum change as the codegen lanes
	// judge it (gomodgen.go), set by plan like ForgePin. Nil: both lanes run
	// for a go.mod or go.sum change.
	GoModGen *GoModGen
}

// LoadGraph reads the module's package graph with `go list` (default tags: what
// `task test:short` builds) and scans the sources for what their tests read.
func LoadGraph(ctx context.Context, root, module string, tracked []string) (*Graph, error) {
	list, err := goList(ctx, root)
	if err != nil {
		return nil, err
	}
	return buildGraph(root, module, tracked, list), nil
}

func buildGraph(root, module string, tracked []string, list []listPkg) *Graph {
	g := &Graph{
		Module:    module,
		DirPkg:    map[string]string{},
		Files:     map[string]FileInfo{},
		HasEmbed:  map[string]bool{},
		TestDeps:  map[string]map[string]bool{},
		BuildDeps: map[string]map[string]bool{},
		Readers:   map[string][]string{},
		Walkers:   map[string]bool{},
		DBTests:   map[string]bool{},

		DirectImports: map[string]map[string]bool{},
	}
	ix := &indexer{g: g, root: root, module: module, pkgDirs: map[string]string{}}
	ix.index(list)
	for _, p := range list {
		if ix.ownPackage(p) {
			g.BuildDeps[p.ImportPath] = depSet(p, module)
			imp := map[string]bool{}
			for _, list := range [][]string{p.Imports, p.TestImports, p.XTestImports} {
				for _, i := range list {
					if b := base(i); graphDep(b, module) && b != p.ImportPath {
						imp[b] = true
					}
				}
			}
			g.DirectImports[p.ImportPath] = imp
			continue
		}
		if p.ForTest == "" && strings.HasSuffix(p.ImportPath, ".test") {
			pkg := strings.TrimSuffix(p.ImportPath, ".test")
			if strings.HasPrefix(pkg, module) {
				g.TestDeps[pkg] = depSet(p, module)
				g.TestDeps[pkg][pkg] = true
			}
		}
	}
	scanSources(g, ix.pkgDirs, tracked)
	return g
}

// graphDep reports whether the graph records an import path as a
// dependency: a package of the module, or of forge.
func graphDep(p, module string) bool { return strings.HasPrefix(p, module) || isForgePkg(p) }

func depSet(p listPkg, module string) map[string]bool {
	set := map[string]bool{strings.TrimSuffix(p.ImportPath, ".test"): true}
	for _, d := range p.Deps {
		if b := base(d); graphDep(b, module) {
			set[b] = true
		}
	}
	return set
}

type indexer struct {
	g       *Graph
	root    string
	module  string
	pkgDirs map[string]string
}

func (ix *indexer) relDir(abs string) string {
	r, err := filepath.Rel(ix.root, abs)
	if err != nil {
		return abs
	}
	return filepath.ToSlash(r)
}

// ownPackage is a real package of this module (not a test variant, test main or
// external dependency).
func (ix *indexer) ownPackage(p listPkg) bool {
	return p.ForTest == "" && !strings.HasSuffix(p.ImportPath, ".test") && p.Dir != "" &&
		strings.HasPrefix(p.ImportPath, ix.module) && !strings.Contains(p.ImportPath, " ")
}

func (ix *indexer) index(list []listPkg) {
	for _, p := range list {
		if !ix.ownPackage(p) {
			continue
		}
		dir := ix.relDir(p.Dir)
		ix.g.DirPkg[dir] = p.ImportPath
		ix.pkgDirs[p.ImportPath] = p.Dir
		add := func(names []string, kind FileKind) {
			for _, n := range names {
				ix.g.Files[path.Join(dir, n)] = FileInfo{Pkg: p.ImportPath, Kind: kind}
			}
		}
		add(p.GoFiles, KindCode)
		add(p.TestGoFiles, KindTest)
		add(p.XTestGoFiles, KindTest)
		for _, names := range [][]string{p.EmbedFiles, p.TestEmbedFiles, p.XTestEmbedFiles} {
			for _, n := range names {
				f := path.Join(dir, n)
				if _, isGo := ix.g.Files[f]; !isGo {
					ix.g.Files[f] = FileInfo{Pkg: p.ImportPath, Kind: KindCode, Embedded: true}
				}
			}
		}
		if len(p.EmbedPatterns) > 0 || len(p.EmbedFiles) > 0 || len(p.TestEmbedFiles) > 0 || len(p.XTestEmbedFiles) > 0 {
			ix.g.HasEmbed[p.ImportPath] = true
		}
	}
	for _, p := range list {
		if !ix.ownPackage(p) {
			continue
		}
		dir := ix.relDir(p.Dir)
		for _, n := range p.IgnoredGoFiles {
			if f := path.Join(dir, n); ix.g.Files[f] == (FileInfo{}) {
				ix.g.Files[f] = FileInfo{Pkg: p.ImportPath, Kind: KindIgnored}
			}
		}
	}
}

// ── what a package's tests read ─────────────────────────────────────────────

// dbHelpers are the identifiers that make a test DB-backed: the helpers in
// internal/db/testutil.go (SetupTestDB also prefixes SetupTestDBWithRawDB)
// and internal/store/storetest.
var dbHelpers = []string{"SetupTestDB", "NewTestRepo", "NewTestDatabase", "storetest.New(", "cloneTestTemplate"}

// scanSources finds, per package: the tracked repo paths its Go sources name as
// string literals (alone, or joined as consecutive arguments of one call, the
// way filepath.Join(root, "deploy", "kcl") spells a path); whether it walks
// the whole tree; and whether its tests use the DB helpers. It over-approximates
// on purpose: a package selected for no reason costs seconds; one wrongly
// skipped costs a broken main. The one place it does not is a Join whose
// anchor it can see (literalCandidates): there the anchor decides.
func scanSources(g *Graph, pkgDirs map[string]string, tracked []string) {
	tr := newTrackedIndex(tracked)
	relDirs := make(map[string]string, len(g.DirPkg))
	for rel, pkg := range g.DirPkg {
		relDirs[pkg] = rel
	}
	for pkg, dir := range pkgDirs {
		src := readPackageSources(dir, relDirs[pkg])
		if src.walker {
			g.Walkers[pkg] = true
			if run := src.walkerRun(); run != "" {
				if g.WalkerRun == nil {
					g.WalkerRun = map[string]string{}
				}
				g.WalkerRun[pkg] = run
			}
		}
		if src.db {
			g.DBTests[pkg] = true
		}
		if !src.locatesRoot {
			// A package that never locates the repo root reads only its own directory.
			continue
		}
		if reads := tr.reads(src.candidates); len(reads) > 0 {
			g.Readers[pkg] = reads
		}
	}
}

type trackedIndex struct {
	files map[string]bool
	dirs  map[string]bool
}

func newTrackedIndex(tracked []string) *trackedIndex {
	t := &trackedIndex{files: map[string]bool{}, dirs: map[string]bool{}}
	for _, f := range tracked {
		t.files[f] = true
		for d := path.Dir(f); d != "." && d != "/"; d = path.Dir(d) {
			t.dirs[d] = true
		}
	}
	return t
}

// resolve maps a literal to the tracked file or directory it names. An
// unanchored literal may be relative to anywhere, so its leading ./ and ../
// are dropped; an anchored one is already repo-relative, and a path that
// climbs out of the repo names nothing in it.
func (t *trackedIndex) resolve(c string, anchored bool) (string, bool) {
	// A path literal has no whitespace; prose is not a read.
	if strings.ContainsAny(c, " \t\n") {
		return "", false
	}
	for !anchored && (strings.HasPrefix(c, "../") || strings.HasPrefix(c, "./")) {
		c = strings.TrimPrefix(strings.TrimPrefix(c, "../"), "./")
	}
	c = path.Clean(c)
	if c == "." || c == "" || strings.HasPrefix(c, "/") || strings.HasPrefix(c, "..") {
		return "", false
	}
	if i := strings.IndexAny(c, "*?[{%$"); i >= 0 {
		c = c[:i]
		j := strings.LastIndex(c, "/")
		if j < 0 {
			return "", false
		}
		c = c[:j]
	}
	if t.files[c] || t.dirs[c] {
		return c, true
	}
	return "", false
}

func (t *trackedIndex) reads(cands []candidate) []string {
	seen := map[string]bool{}
	var reads []string
	for _, c := range cands {
		r, ok := t.resolve(c.path, c.anchored)
		if !ok {
			continue
		}
		// A bare word ("deploy", "api", "docs", "db") is also a label or a
		// table: it names a directory only as an argument of a path call
		// or when its anchor is known; alone it counts only when it is a
		// real file at the repo root.
		if !strings.Contains(r, "/") && !c.anchored && !c.dirArg && !t.files[r] {
			continue
		}
		if !seen[r] {
			seen[r] = true
			reads = append(reads, r)
		}
	}
	sort.Strings(reads)
	return reads
}

type pkgSources struct {
	candidates  []candidate
	locatesRoot bool
	walker      bool
	// walkerTests are the tests the walking files declare, sorted;
	// walkerHelper: one of those files declares none.
	walkerTests  []string
	walkerHelper bool
	db           bool
}

// candidate is a string of a package's sources that may name a repo path.
type candidate struct {
	path string
	// anchored: path is repo-relative because its anchor is known (joined
	// onto the repo root or the package directory), so any tracked file or
	// directory it names is a read, bare words included.
	anchored bool
	// dirArg: a lone literal argument of a path call whose anchor is unknown.
	dirArg bool
}

var rootMarkers = []string{
	"repoRoot(", "RepoRoot(", "repoRootFromTest(", "runtime.Caller(", `".."`, `"../`, "git rev-parse", "findRoot", `"go.mod"`, "os.Getwd(",
}

// readPackageSources scans the Go files of the package in dir, whose
// repo-relative directory is rel.
func readPackageSources(dir, rel string) pkgSources {
	var out pkgSources
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		src, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		text := string(src)
		isTest := strings.HasSuffix(e.Name(), "_test.go")
		walks := isTest && isTreeWalker(text)
		if walks {
			out.walker = true
		}
		if isTest {
			for _, h := range dbHelpers {
				if strings.Contains(text, h) {
					out.db = true
					break
				}
			}
		}
		for _, m := range rootMarkers {
			if strings.Contains(text, m) {
				out.locatesRoot = true
				break
			}
		}
		f, err := parser.ParseFile(fset, e.Name(), src, parser.SkipObjectResolution)
		if err != nil {
			out.walkerHelper = out.walkerHelper || walks
			continue
		}
		if walks {
			tests := testFuncs(f)
			out.walkerHelper = out.walkerHelper || len(tests) == 0
			out.walkerTests = append(out.walkerTests, tests...)
		}
		files = append(files, f)
	}
	sort.Strings(out.walkerTests)
	rf := findRootFacts(files)
	for _, f := range files {
		out.candidates = append(out.candidates, literalCandidates(f, rel, rf)...)
	}
	return out
}

// TreeWalkers lists the root module's packages whose tests walk the whole
// tree (Graph.Walkers, by the same isTreeWalker scan), as "./dir\t<run>"
// lines, sorted: run is the -run pattern of the tests the walking files
// declare (^(TestA|TestB)$), or empty when one of them declares none (a
// helper the package's other tests call: the whole package). It needs one
// plain `go list` rather than LoadGraph's, and no diff, so control-plane's PR
// check (scripts/pr/check.sh, guards-walkers) asks on every Go change: a
// guard reads every Go file, so its package is selected by no import edge and
// no path the diff names.
func TreeWalkers(ctx context.Context, root string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "go", "list", "-e", "-f", "{{.Dir}}", "./...")
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list ./...: %w\n%s", err, stderr.String())
	}
	var walkers []string
	for _, dir := range strings.Fields(string(out)) {
		r, err := filepath.Rel(root, dir)
		if err != nil || strings.HasPrefix(r, "..") {
			continue
		}
		r = filepath.ToSlash(r)
		src := readPackageSources(dir, r)
		if !src.walker {
			continue
		}
		walkers = append(walkers, "./"+r+"\t"+src.walkerRun())
	}
	sort.Strings(walkers)
	return walkers, nil
}

// walkerRun is the -run pattern of the tests the walking files declare
// (^(TestA|TestB)$), or "" when one of them declares none: a helper the
// package's other tests call, so the whole package.
func (s pkgSources) walkerRun() string {
	if s.walkerHelper || len(s.walkerTests) == 0 {
		return ""
	}
	return "^(" + strings.Join(s.walkerTests, "|") + ")$"
}

// isTreeWalker reports whether a test file reads Go files across the tree: by
// walking a directory, by listing them with `git ls-files`, or by following
// the import graph from the repository root (os.ReadDir and parser.ParseFile).
// It filters on a Go suffix literal: ".go", "_test.go" (internal/viewertest's
// matrix over every test file), ".connect.go" and the like; a file name such
// as "main.go" is a fixture, not a filter. A test file that walks a tree of
// its own (a fixture, a scaffold) says so with notTreeWalker, and its package
// is then selected by what it names, as any reader's. The same scan as
// control-plane's tools/ci-affected.
func isTreeWalker(text string) bool {
	if strings.Contains(text, notTreeWalker) {
		return false
	}
	lists := strings.Contains(text, "WalkDir(") || strings.Contains(text, "filepath.Walk(") || strings.Contains(text, `"ls-files"`) ||
		strings.Contains(text, "os.ReadDir(") && strings.Contains(text, "parser.ParseFile(") && strings.Contains(text, `".."`)
	return lists && goSuffixLit.MatchString(text)
}

// testFuncs lists the top-level Test functions f declares.
func testFuncs(f *ast.File) []string {
	var out []string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || !strings.HasPrefix(fn.Name.Name, "Test") || fn.Name.Name == "TestMain" {
			continue
		}
		out = append(out, fn.Name.Name)
	}
	return out
}

// notTreeWalker, in a comment of a test file, opts it out of isTreeWalker.
const notTreeWalker = "test-affected:" + "not-a-tree-walker" // split: this file is no walker either

// goSuffixLit is a string literal that is a Go file suffix: ".go", or one
// starting with "." or "_" that ends in .go.
var goSuffixLit = regexp.MustCompile(`"([._][A-Za-z0-9_.]*)?\.go"`)

// literalCandidates lists the strings of one file that may name a repo path.
//
// A Join is judged by its anchor, the first argument, because that is the
// directory the literals after it are relative to:
//
//   - literals from the first argument on are relative to the package
//     directory, where go test runs: filepath.Join("..", "..", "frontends", "web", "src")
//     in internal/grpc names frontends/web/src;
//   - literals joined onto the repo root (rootFacts.locates) name that path
//     under the root: filepath.Join(repoRoot(t), "scripts", name) names
//     scripts;
//   - literals joined onto anything else (t.TempDir(), a fixture's checkout,
//     a workspace) name a path under that directory, not in this repo, and
//     are no read at all: filepath.Join(ws, "web") is a fixture's web
//     checkout, not frontends/web/.
//
// Every other literal is judged alone, as it always was: a multi-segment
// literal that matches a tracked path is a read wherever it is anchored, and a
// bare word only when it is a file at the repo root.
func literalCandidates(f *ast.File, rel string, rf *rootFacts) []candidate {
	var cands []candidate
	for _, decl := range f.Decls {
		local := map[string]bool{}
		if fd, ok := decl.(*ast.FuncDecl); ok && fd.Body != nil {
			local = rf.localRoots(fd.Body)
		}
		judged := map[*ast.BasicLit]bool{}
		ast.Inspect(decl, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				if isJoinCall(x) {
					cands = append(cands, joinCandidates(x, rel, rf, local)...)
					for _, a := range x.Args {
						if b, ok := a.(*ast.BasicLit); ok {
							judged[b] = true
						}
					}
				} else {
					cands = append(cands, callCandidates(x)...)
				}
			case *ast.BasicLit:
				if s, ok := strLit(x); ok && !judged[x] {
					cands = append(cands, candidate{path: s})
				}
			}
			return true
		})
	}
	return cands
}

// joinCandidates is what one Join names, by its anchor (literalCandidates).
// Only the literals right after the anchor count: a run after a second
// non-literal argument is under a directory nothing here knows.
func joinCandidates(x *ast.CallExpr, rel string, rf *rootFacts, local map[string]bool) []candidate {
	if len(x.Args) == 0 {
		return nil
	}
	lits := func(from int) []string {
		var run []string
		for _, a := range x.Args[from:] {
			s, ok := rf.literal(a)
			if !ok {
				break
			}
			run = append(run, s)
		}
		return run
	}
	if run := lits(0); len(run) > 0 {
		joined := path.Join(run...)
		if path.IsAbs(joined) {
			return nil // under /, not in this repo
		}
		cands := []candidate{{path: path.Join(rel, joined), anchored: true}}
		if strings.Contains(joined, "/") {
			// The joined path may be handed to a child that runs at the
			// repo root: a full tracked path is a read wherever it runs.
			cands = append(cands, candidate{path: joined})
		}
		return cands
	}
	if run := lits(1); len(run) > 0 && rf.locates(x.Args[0], local) {
		return []candidate{{path: path.Join(run...), anchored: true}}
	}
	return nil
}

// isJoinCall is filepath.Join or path.Join.
func isJoinCall(c *ast.CallExpr) bool {
	sel, ok := c.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Join" {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && (id.Name == "filepath" || id.Name == "path")
}

// callCandidates joins the consecutive literal arguments of one call into the
// path they spell: readRepoFile(t, "deploy", "kcl") names deploy/kcl.
func callCandidates(x *ast.CallExpr) []candidate {
	var cands []candidate
	var run []string
	pathy := isPathCall(x)
	flush := func() {
		switch {
		case len(run) > 1:
			cands = append(cands, candidate{path: strings.Join(run, "/")})
		case len(run) == 1 && pathy && len(x.Args) > 1:
			cands = append(cands, candidate{path: run[0], dirArg: true})
		}
		run = nil
	}
	for _, a := range x.Args {
		if s, ok := strLit(a); ok {
			run = append(run, s)
		} else {
			flush()
		}
	}
	flush()
	return cands
}

func isPathCall(c *ast.CallExpr) bool {
	var name string
	switch f := c.Fun.(type) {
	case *ast.SelectorExpr:
		name = f.Sel.Name
	case *ast.Ident:
		name = f.Name
	}
	switch name {
	case "Join", "ReadFile", "ReadDir", "Glob", "Stat", "Open", "WalkDir", "Walk", "Abs", "Rel", "Dir", "Clean":
		return true
	}
	lower := strings.ToLower(name)
	return strings.Contains(lower, "path") || strings.Contains(lower, "read")
}

func strLit(e ast.Expr) (string, bool) {
	b, ok := e.(*ast.BasicLit)
	if !ok || b.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(b.Value)
	if err != nil {
		return "", false
	}
	return s, true
}
