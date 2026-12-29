package lint

// golangci-lint sees only the files the build tags it is given select. A file
// behind `//go:build integration` is invisible to a run with no tags, so a
// finding in it (control-plane, 2026-10-22: noctx in an integration test) was
// reported by the project's CI, which lints once per tag set, and not by
// `forge lint`, which linted once.
//
// The default pass stays as it was: golangci-lint applies the project's own
// `run.build-tags` to it. On top of that, every other tag that gates a file in
// the tree is linted over the packages holding such files, and only those: a
// pass over ./... would lint every untagged package a second time. Tags share
// a pass where that changes no package's build (groupBuildTags); one that
// combines with another through `!tag`, `&&` or a shared package does not (a
// file tagged `!integration` is DROPPED by a pass with integration set).

import (
	"bufio"
	"go/ast"
	"go/build"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/forge/internal/dirpath"
)

// buildTagPackages is one build tag and the package directories (relative to
// the module root, "./a/b") holding a file that only that tag builds.
type buildTagPackages struct {
	tag  string
	dirs []string
}

// builtinTags are the tags the toolchain defines. None of them is a tag a
// project opts into, so none of them gets a pass of its own.
var builtinTags = map[string]bool{
	"ignore": true, "cgo": true, "gc": true, "gccgo": true, "unix": true,
	"race": true, "msan": true, "asan": true, "purego": true, "boringcrypto": true,
}

var knownGOOS = map[string]bool{
	"aix": true, "android": true, "darwin": true, "dragonfly": true, "freebsd": true,
	"hurd": true, "illumos": true, "ios": true, "js": true, "linux": true, "nacl": true,
	"netbsd": true, "openbsd": true, "plan9": true, "solaris": true, "wasip1": true,
	"windows": true, "zos": true,
}

var knownGOARCH = map[string]bool{
	"386": true, "amd64": true, "amd64p32": true, "arm": true, "armbe": true, "arm64": true,
	"arm64be": true, "loong64": true, "mips": true, "mipsle": true, "mips64": true,
	"mips64le": true, "mips64p32": true, "mips64p32le": true, "ppc": true, "ppc64": true,
	"ppc64le": true, "riscv": true, "riscv64": true, "s390": true, "s390x": true,
	"sparc": true, "sparc64": true, "wasm": true,
}

// toolPinTag is the conventional tag of a tools.go file. It pins tool
// dependencies with blank imports of `package main` programs, which the Go
// type checker refuses ("is a program, not an importable package"), so a pass
// under it can only fail. It is never a project's own build.
const toolPinTag = "tools"

func isToolchainTag(tag string) bool {
	return tag == toolPinTag || builtinTags[tag] || knownGOOS[tag] || knownGOARCH[tag] || strings.HasPrefix(tag, "go1.")
}

// hostTag reports the tags true on the machine linting.
func hostTag(tag string) bool {
	switch tag {
	case runtime.GOOS, runtime.GOARCH, "gc":
		return true
	case "unix":
		return runtime.GOOS != "windows" && runtime.GOOS != "plan9" && runtime.GOOS != "js" && runtime.GOOS != "wasip1"
	}
	return strings.HasPrefix(tag, "go1.")
}

// constrainedFile is a Go file of the module whose build constraint names a
// project-defined tag.
type constrainedFile struct {
	dir  string // relative to the module root, "./a/b"
	expr constraint.Expr
	test bool // a _test.go file: no other package's build holds it
	pin  bool // isToolPinFile
}

// constrainedFiles walks the module at root for the files whose build
// constraint names a project-defined tag.
func constrainedFiles(root string) []constrainedFile {
	var out []constrainedFile
	_ = dirpath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if p == root {
				return nil
			}
			if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "node_modules" || name == "vendor" || name == "testdata" {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil {
				return filepath.SkipDir // another module: not this run's packages
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") {
			return nil
		}
		expr := goBuildExpr(p)
		if expr == nil {
			return nil
		}
		rel, err := filepath.Rel(root, filepath.Dir(p))
		if err != nil {
			return nil
		}
		dir := "."
		if rel != "." {
			dir = "./" + filepath.ToSlash(rel)
		}
		if len(projectTags(expr)) > 0 {
			out = append(out, constrainedFile{dir: dir, expr: expr, test: strings.HasSuffix(name, "_test.go"), pin: isToolPinFile(p)})
		}
		return nil
	})
	return out
}

// discoverBuildTags returns, per project-defined tag, the packages whose files
// only that tag builds. Tags sort, and so do directories.
func discoverBuildTags(files []constrainedFile) []buildTagPackages {
	byTag := map[string]map[string]bool{}
	hasCode := map[string]bool{}
	for _, f := range files {
		for _, tag := range projectTags(f.expr) {
			if !builtOnlyUnder(f.expr, tag) {
				continue
			}
			if !f.pin {
				hasCode[tag] = true
			}
			if byTag[tag] == nil {
				byTag[tag] = map[string]bool{}
			}
			byTag[tag][f.dir] = true
		}
	}
	var out []buildTagPackages
	for tag, set := range byTag {
		if !hasCode[tag] {
			continue // every file under it is a tool pin: nothing to lint
		}
		dirs := make([]string, 0, len(set))
		for d := range set {
			dirs = append(dirs, d)
		}
		sort.Strings(dirs)
		out = append(out, buildTagPackages{tag: tag, dirs: dirs})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].tag < out[j].tag })
	return out
}

// groupBuildTags splits sets into the golangci-lint passes that lint them. Each
// pass loads its packages' dependencies again, so tags share one whenever every
// package in it is built from exactly the files its own tag alone selects: the
// pass then finds what a pass per tag finds. A tag that would change another's
// build starts a pass of its own, and one of configTags needs none: it is set in
// every pass. Only this module's files are compared; a dependency that reads a
// tag of the same name is built with it.
func groupBuildTags(sets []buildTagPackages, files []constrainedFile, configTags []string) [][]buildTagPackages {
	var groups [][]buildTagPackages
next:
	for _, set := range sets {
		if slices.Contains(configTags, set.tag) {
			continue
		}
		for i, g := range groups {
			if joined := slices.Concat(g, []buildTagPackages{set}); sameBuildTogether(joined, files, configTags) {
				groups[i] = joined
				continue next
			}
		}
		groups = append(groups, []buildTagPackages{set})
	}
	return groups
}

// sameBuildTogether reports whether every file a pass over group can compile is
// in the build with all of the group's tags set exactly when it is with only
// the tag its package is there for. A non-test file counts for every tag,
// wherever it is: any package of the group may import it.
func sameBuildTogether(group []buildTagPackages, files []constrainedFile, configTags []string) bool {
	all := append([]string{}, configTags...)
	for _, set := range group {
		all = append(all, set.tag)
	}
	for _, f := range files {
		together := builtUnder(f.expr, all)
		for _, set := range group {
			if f.test && !slices.Contains(set.dirs, f.dir) {
				continue
			}
			if builtUnder(f.expr, slices.Concat(configTags, []string{set.tag})) != together {
				return false
			}
		}
	}
	return true
}

// goBuildExpr returns the build constraint of the Go file at p, or nil, read as
// go/build reads it: the //go:build line above the package clause, or without
// one every `// +build` line of the leading // comments, up to their last blank
// line.
func goBuildExpr(p string) constraint.Expr {
	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	var legacy, unended constraint.Expr // unended: since the last blank line
	leading := true                     // only // comments and blank lines so far
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "package ") || line == "package" {
			break
		}
		if constraint.IsGoBuild(line) {
			expr, err := constraint.Parse(line)
			if err != nil {
				return nil
			}
			return expr
		}
		switch {
		case line == "" && leading:
			legacy, unended = andExpr(legacy, unended), nil
		case !strings.HasPrefix(line, "//"):
			leading = false
		case leading && constraint.IsPlusBuild(line):
			if expr, err := constraint.Parse(line); err == nil {
				unended = andExpr(unended, expr)
			}
		}
	}
	return legacy
}

// andExpr is x && y, where nil is no constraint.
func andExpr(x, y constraint.Expr) constraint.Expr {
	if x == nil {
		return y
	}
	if y == nil {
		return x
	}
	return &constraint.AndExpr{X: x, Y: y}
}

// isToolPinFile reports a Go file that declares nothing but blank imports:
// the shape of tools.go under whatever tag a project gave it.
func isToolPinFile(p string) bool {
	f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.SkipObjectResolution)
	if err != nil || len(f.Decls) == 0 {
		return false
	}
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.IMPORT {
			return false
		}
		for _, sp := range gd.Specs {
			if is, ok := sp.(*ast.ImportSpec); !ok || is.Name == nil || is.Name.Name != "_" {
				return false
			}
		}
	}
	return true
}

func exprTags(e constraint.Expr) []string {
	seen := map[string]bool{}
	var walk func(constraint.Expr)
	walk = func(e constraint.Expr) {
		switch x := e.(type) {
		case *constraint.TagExpr:
			seen[x.Tag] = true
		case *constraint.NotExpr:
			walk(x.X)
		case *constraint.AndExpr:
			walk(x.X)
			walk(x.Y)
		case *constraint.OrExpr:
			walk(x.X)
			walk(x.Y)
		}
	}
	walk(e)
	tags := make([]string, 0, len(seen))
	for t := range seen {
		tags = append(tags, t)
	}
	sort.Strings(tags)
	return tags
}

// projectTags is exprTags less the toolchain's own.
func projectTags(e constraint.Expr) []string {
	return slices.DeleteFunc(exprTags(e), isToolchainTag)
}

// builtUnder reports whether the file is built on this host with tags set.
func builtUnder(e constraint.Expr, tags []string) bool {
	return e.Eval(func(t string) bool {
		return slices.Contains(tags, t) || hostTag(t) || t == "cgo" && build.Default.CgoEnabled
	})
}

// builtOnlyUnder reports whether the file is built with tag set and not
// without it, on this host: the files a default run cannot see.
func builtOnlyUnder(e constraint.Expr, tag string) bool {
	with := e.Eval(func(t string) bool { return t == tag || hostTag(t) })
	without := e.Eval(hostTag)
	return with && !without
}

// golangciConfigBuildTags returns run.build-tags from the golangci-lint
// config a run in dir loads. golangci-lint applies them to the default pass
// itself, so forge must not repeat them as a pass of their own.
func golangciConfigBuildTags(dir string) []string {
	cfg := findGolangciConfig(dir)
	if cfg == "" || strings.HasSuffix(cfg, ".toml") {
		return nil
	}
	raw, err := os.ReadFile(cfg)
	if err != nil {
		return nil
	}
	var doc struct {
		Run struct {
			BuildTags []string `yaml:"build-tags"`
		} `yaml:"run"`
	}
	if yaml.Unmarshal(raw, &doc) != nil {
		return nil
	}
	return doc.Run.BuildTags
}

// scopeBuildTags narrows sets to the packages the run's package patterns
// (`./...`, `./a/...`, `./a`, `.`) reach, dropping a tag left with none.
func scopeBuildTags(sets []buildTagPackages, patterns []string) []buildTagPackages {
	var out []buildTagPackages
	for _, set := range sets {
		var dirs []string
		for _, d := range set.dirs {
			for _, pat := range patterns {
				if patternReaches(pat, d) {
					dirs = append(dirs, d)
					break
				}
			}
		}
		if len(dirs) > 0 {
			out = append(out, buildTagPackages{tag: set.tag, dirs: dirs})
		}
	}
	return out
}

// defaultPassPackages is the package patterns of the default golangci-lint
// pass: patterns, less every pattern under which no Go file builds without a
// project-defined tag. golangci-lint refuses such a pattern ("no go files to
// analyze") instead of reporting nothing, so a scope naming only tagged code
// (reliant's e2e/stories, every file `//go:build e2e`) failed the lane while
// the tag's own pass would have linted it cleanly. Those files still get
// their tag's pass: scopeBuildTags reaches them through the full patterns.
//
// The whole module (nil patterns, golangci-lint's own ./...; or ./... itself)
// is kept as is: what it holds is golangci-lint's to judge, and an unscoped
// run stays the invocation it always was. A non-empty patterns that filters
// down to nothing returns run false: an empty argument list would lint the
// whole module instead.
func defaultPassPackages(root string, patterns, configTags []string) (pkgs []string, run bool) {
	if len(patterns) == 0 {
		return patterns, true
	}
	ctx := build.Default
	ctx.BuildTags = configTags
	for _, pat := range patterns {
		if whole := path.Clean("./"+filepath.ToSlash(pat)) == "..."; whole || patternHasDefaultFile(&ctx, root, pat) {
			pkgs = append(pkgs, pat)
		}
	}
	return pkgs, len(pkgs) > 0
}

// patternHasDefaultFile reports whether a Go file under pattern (`./a/...`,
// `./a`, `.`) is in the build ctx describes: its //go:build line and its
// _GOOS/_GOARCH name suffix both hold. Test files count; golangci-lint lints
// them.
func patternHasDefaultFile(ctx *build.Context, root, pattern string) bool {
	pattern = filepath.ToSlash(pattern)
	recursive := pattern == "..." || strings.HasSuffix(pattern, "/...")
	base := filepath.Join(root, filepath.FromSlash(strings.TrimSuffix(strings.TrimSuffix(pattern, "..."), "/")))
	if _, err := os.Stat(filepath.Join(base, "go.mod")); err == nil && filepath.Clean(base) != filepath.Clean(root) {
		return false // another module: not this run's packages
	}
	found := false
	_ = dirpath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // an unreadable subtree is simply not counted
		}
		if d.IsDir() {
			if p == base {
				return nil
			}
			name := d.Name()
			if !recursive || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") ||
				name == "node_modules" || name == "vendor" || name == "testdata" {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil {
				return filepath.SkipDir // another module: not this run's packages
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		if ok, err := ctx.MatchFile(filepath.Dir(p), d.Name()); err == nil && ok {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}

func patternReaches(pattern, dir string) bool {
	pattern = filepath.ToSlash(pattern)
	recursive := pattern == "..." || strings.HasSuffix(pattern, "/...")
	pattern = strings.TrimSuffix(strings.TrimSuffix(pattern, "..."), "/")
	pattern = path.Clean("./" + strings.TrimPrefix(pattern, "./"))
	base := pattern
	if base != "." {
		base = "./" + base
	}
	if recursive {
		return base == "." || dir == base || strings.HasPrefix(dir, base+"/")
	}
	return dir == base
}
