package cli

// generate_validate_testcheck.go — the validate step checks _test.go files
// with the type checker, not the compiler.
//
// The validate step must still answer what go list -test answered: does each
// _test.go compile (a forge-owned one that does not fails the run, a
// user-owned one is a caveat, validateTestFiles)? Compiling the test variants
// answered it by writing a second copy of every package that has tests into
// the Go build cache, once per distinct tree: 70% of the validate's cache
// fill, and the validate was most of the cache fill of a shared build host.
// Nothing reads those entries unless `go test` later runs that exact tree.
//
// So each test variant is type-checked here, in process, with go/types — the
// compiler's own front end (types2) shares its checker and its messages — and
// every dependency is imported from the export data the non-test
// `go list -export -deps ./...` already compiled:
//
//   - the in-package variant ("p [p.test]") checks p's GoFiles and
//     TestGoFiles as one package;
//   - the external one ("p_test [p.test]") checks XTestGoFiles with that
//     variant standing in for p. A dependency q that imports p (cmd/go
//     recompiles it for the test) is read from q's ordinary export data: the
//     importer resolves q's references to p's objects by name in the
//     variant, whose non-test declarations are p's own. Both checks of one
//     package share one importer, so a dependency's types are one set of
//     objects on both sides of that boundary;
//   - a package only the tests import (testing, testify) has no export data
//     yet, so those packages alone are compiled, with one more
//     `go list -export -deps` over them: ordinary packages, the entries
//     `go test` reads too;
//   - go test's load check of test function signatures ("wrong signature for
//     TestX") is applied as cmd/go applies it, since the type checker cannot
//     know it.
//
// They report as go list -test did: a variant with errors becomes a
// listedPackage with ForTest set and the diagnostics in Error under its
// `# p [p.test]` header, paths relative to the project as cmd/go prints them,
// at most the compiler's first ten errors, so classifyCompile and
// validateTestFiles read them unchanged.
//
// Fallback: a package with cgo files (or a test importing "C") is compiled
// with go list -export -test, as before: the type checker cannot run cgo. Only
// those packages' test variants then reach the cache.

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"go/types"
	goversion "go/version"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/tools/go/gcexportdata"

	"github.com/reliant-labs/forge/internal/goexec"
)

// testCheckFields are the `go list -json` fields the test type check reads,
// beside compileFields.
const testCheckFields = compileFields + ",Export,TestGoFiles,XTestGoFiles,TestImports,XTestImports,ImportMap,Module"

// testOnlyFields are what the test type check reads of a package only tests
// import.
const testOnlyFields = "ImportPath,Name,Export,Error,DepsErrors"

// maxCompilerErrors is how many errors the compiler reports before it stops
// ("too many errors"); the type check reports no more, so the caveat counts
// what go list -test counted.
const maxCompilerErrors = 10

// checkTestVariants type-checks the test variants of the root packages in
// pkgs (listed with testCheckFields) and returns the variants that fail, in
// go list -test's shape.
func checkTestVariants(projectDir string, pkgs []*listedPackage, flags, env []string) ([]*listedPackage, error) {
	absDir, err := filepath.Abs(projectDir)
	if err != nil {
		return nil, err
	}
	exports := newExportIndex(pkgs)

	var roots, compiled []*listedPackage
	for _, p := range pkgs {
		if p.DepOnly || p.testBuild() || (len(p.TestGoFiles) == 0 && len(p.XTestGoFiles) == 0) {
			continue
		}
		if len(p.DepsErrors) > 0 || (p.Error != nil && !strings.HasPrefix(p.Error.Err, "# ")) {
			// A dependency that does not compile, or a load error: cmd/go
			// compiled none of the test variant either, and the error is
			// the package's own, reported by the build verdict.
			continue
		}
		if len(p.CgoFiles) > 0 || slices.Contains(p.TestImports, "C") || slices.Contains(p.XTestImports, "C") {
			compiled = append(compiled, p)
			continue
		}
		roots = append(roots, p)
	}

	var missing []string
	seen := map[string]bool{}
	for _, p := range roots {
		for _, imp := range slices.Concat(p.TestImports, p.XTestImports) {
			path := p.resolveImport(imp)
			if path == "unsafe" || path == p.ImportPath || seen[path] || exports.has(path) {
				continue
			}
			seen[path] = true
			missing = append(missing, path)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		extra, err := listCompiled(projectDir, testOnlyFields, flags, env, missing...)
		if err != nil {
			return nil, err
		}
		exports.add(extra)
	}

	var out []*listedPackage
	if len(roots) > 0 {
		sizes, err := goSizes(projectDir, env)
		if err != nil {
			return nil, err
		}
		results := make([][]*listedPackage, len(roots))
		sem := make(chan struct{}, runtime.GOMAXPROCS(0))
		var wg sync.WaitGroup
		for i, p := range roots {
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer func() { <-sem; wg.Done() }()
				results[i] = checkPackageTests(absDir, p, exports, sizes)
			}()
		}
		wg.Wait()
		for _, r := range results {
			out = append(out, r...)
		}
	}

	if len(compiled) > 0 {
		paths := make([]string, len(compiled))
		for i, p := range compiled {
			paths[i] = p.ImportPath
		}
		listed, err := listCompiled(projectDir, compileFields, append([]string{"-test"}, flags...), env, paths...)
		if err != nil {
			return nil, err
		}
		for _, p := range listed {
			if p.testBuild() && (p.Error != nil || len(p.DepsErrors) > 0) {
				out = append(out, p)
			}
		}
	}
	return out, nil
}

// resolveImport maps an import path as written to the package go list
// resolved it to (vendoring); most are the identity.
func (p *listedPackage) resolveImport(path string) string {
	if to, ok := p.ImportMap[path]; ok {
		return to
	}
	return path
}

// exportIndex is where each listed package's export data is — a file go
// list compiled, or the bytes the screen wrote (generate_validate_screen.go)
// — and why a package that has none failed. The screen adds to it while its
// checks read it, so every access holds mu.
type exportIndex struct {
	mu     sync.RWMutex
	files  map[string]string
	data   map[string][]byte
	errors map[string]string
}

func newExportIndex(pkgs []*listedPackage) *exportIndex {
	x := &exportIndex{files: map[string]string{}, data: map[string][]byte{}, errors: map[string]string{}}
	x.add(pkgs)
	return x
}

func (x *exportIndex) add(pkgs []*listedPackage) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, p := range pkgs {
		if p.testBuild() {
			continue
		}
		if p.Export != "" {
			x.files[p.ImportPath] = p.Export
			continue
		}
		if p.exportData != nil {
			x.data[p.ImportPath] = p.exportData
			continue
		}
		if errs := p.errors(); len(errs) > 0 {
			x.errors[p.ImportPath] = strings.TrimSpace(errs[0].text())
		}
	}
}

// setData records export data the screen wrote for path.
func (x *exportIndex) setData(path string, data []byte) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.data[path] = data
}

// lookup returns path's export file or data, or why it has none.
func (x *exportIndex) lookup(path string) (file string, data []byte, failure string, ok bool) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	if f, ok := x.files[path]; ok {
		return f, nil, "", true
	}
	if d, ok := x.data[path]; ok {
		return "", d, "", true
	}
	msg, failed := x.errors[path]
	return "", nil, msg, failed
}

func (x *exportIndex) has(path string) bool {
	_, _, _, ok := x.lookup(path)
	return ok
}

// goSizes returns the compiler's type sizes for the GOARCH the go list run
// built for.
func goSizes(projectDir string, env []string) (types.Sizes, error) {
	cmd := exec.Command("go", "env", "GOARCH")
	cmd.Dir = projectDir
	cmd.Env = goexec.CheckEnv(env...)
	out, err := cmd.Output()
	if err != nil {
		return nil, &listFailure{err: fmt.Errorf("go env GOARCH: %w", err)}
	}
	arch := strings.TrimSpace(string(out))
	sizes := types.SizesFor("gc", arch)
	if sizes == nil {
		return nil, &listFailure{err: fmt.Errorf("no type sizes for GOARCH %q", arch)}
	}
	return sizes, nil
}

// checkPackageTests checks p's test variants and returns those that fail.
func checkPackageTests(absDir string, p *listedPackage, exports *exportIndex, sizes types.Sizes) (out []*listedPackage) {
	testHeader := p.ImportPath + " [" + p.ImportPath + ".test]"
	xtestHeader := p.ImportPath + "_test [" + p.ImportPath + ".test]"
	// The compiler's -lang: the module's go version, as a language version.
	goVersion := ""
	if p.Module != nil && p.Module.GoVersion != "" {
		goVersion = goversion.Lang("go" + p.Module.GoVersion)
	}
	variant := func(importPath, name string, diags []string) {
		if len(diags) == 0 {
			return
		}
		out = append(out, &listedPackage{
			ImportPath: importPath,
			Name:       name,
			Dir:        p.Dir,
			ForTest:    p.ImportPath,
			Error:      &listedPackageError{Err: "# " + importPath + "\n" + strings.Join(diags, "\n") + "\n"},
		})
	}

	fset := token.NewFileSet()
	goFiles := parseFiles(fset, p.Dir, p.GoFiles)
	testFiles := parseFiles(fset, p.Dir, p.TestGoFiles)
	xtestFiles := parseFiles(fset, p.Dir, p.XTestGoFiles)

	// cmd/go loads the test main before anything compiles: a test file that
	// does not parse, or a test function with the wrong signature, fails the
	// test binary however the variants fare. go list reports it after them.
	if e := testMainLoadError(absDir, fset, slices.Concat(testFiles, xtestFiles)); e != nil {
		defer func() {
			out = append(out, &listedPackage{ImportPath: p.ImportPath + ".test", Name: "main", Dir: p.Dir, Error: e})
		}()
	}

	check := &testCheck{absDir: absDir, fset: fset, p: p, sizes: sizes, goVersion: goVersion,
		imp: &exportImporter{fset: fset, exports: exports, owner: p, imports: map[string]*types.Package{}, loaded: map[string]bool{}}}
	// The package under test, as the external tests import it.
	var underTest *types.Package
	if len(p.TestGoFiles) > 0 {
		pkg, diags := check.typeCheck(p.ImportPath, slices.Concat(goFiles, testFiles), nil)
		if len(diags) > 0 {
			variant(testHeader, p.Name, diags)
			return out // cmd/go compiles no external test over a broken variant
		}
		underTest = pkg
	} else if p.Error != nil || !p.checked() {
		return out // the package itself does not compile: no external test either
	}

	if len(p.XTestGoFiles) > 0 {
		_, diags := check.typeCheck(p.ImportPath+"_test", xtestFiles, underTest)
		variant(xtestHeader, p.Name+"_test", diags)
	}
	return out
}

// parsedFile is one source file of a check, or why it did not parse.
type parsedFile struct {
	path string
	file *ast.File
	err  error
}

// parseFiles parses names (relative to dir), in order.
func parseFiles(fset *token.FileSet, dir string, names []string) []parsedFile {
	out := make([]parsedFile, len(names))
	for i, name := range names {
		path := filepath.Join(dir, name)
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments|parser.SkipObjectResolution)
		out[i] = parsedFile{path: path, file: f, err: err}
	}
	return out
}

// testCheck is what the type checks of one package's test variants share.
type testCheck struct {
	absDir    string
	fset      *token.FileSet
	p         *listedPackage
	sizes     types.Sizes
	goVersion string // the compiler's -lang
	// imp is shared by the in-package and the external check: the variant
	// the external test imports refers to its dependencies' objects, so the
	// external test must see the same objects (one "context", not two
	// copies that do not implement each other).
	imp *exportImporter
}

// typeCheck checks files as the package at path and returns it with the
// compiler's diagnostics (compilerErrors). Like the compiler, a package with
// a syntax error reports that and is not type-checked. underTest, when set,
// is what an import of the package under test resolves to.
func (c *testCheck) typeCheck(path string, files []parsedFile, underTest *types.Package) (*types.Package, []string) {
	imp := c.imp
	if underTest != nil {
		imp.imports[c.p.ImportPath] = underTest
		imp.loaded[c.p.ImportPath] = true
	}
	return typeCheckFiles(c.absDir, c.fset, path, c.goVersion, c.sizes, imp, files)
}

// typeCheckFiles checks files as the package at path, importing through
// imp, and returns it with the compiler's diagnostics (compilerErrors).
// Like the compiler, a package with a syntax error reports that and is not
// type-checked. goVersion is the compiler's -lang.
func typeCheckFiles(absDir string, fset *token.FileSet, path, goVersion string, sizes types.Sizes, imp types.Importer, files []parsedFile) (*types.Package, []string) {
	pkg, diags, _ := typeCheckFilesInto(absDir, fset, path, goVersion, sizes, imp, files, &types.Info{})
	return pkg, diags
}

// typeCheckFilesInto is typeCheckFiles recording into info (its
// FileVersions are set here), and returning the checker's own verdict
// beside the diagnostics: an error with no diagnostic is still a failure.
func typeCheckFilesInto(absDir string, fset *token.FileSet, path, goVersion string, sizes types.Sizes, imp types.Importer, files []parsedFile, info *types.Info) (*types.Package, []string, error) {
	diags := newCompilerErrors(absDir, files)
	asts := make([]*ast.File, 0, len(files))
	for _, f := range files {
		var list scanner.ErrorList
		if errors.As(f.err, &list) {
			for _, e := range list {
				diags.add(e.Pos, "syntax error: "+e.Msg)
			}
		} else if f.err != nil {
			diags.add(token.Position{Filename: f.path}, f.err.Error())
		}
		if f.file != nil {
			asts = append(asts, f.file)
		}
	}
	if diags.n > 0 {
		return nil, diags.lines(), errors.New("syntax error")
	}

	info.FileVersions = map[*ast.File]string{}
	byName := map[string]*ast.File{}
	for _, f := range asts {
		byName[fset.Position(f.Package).Filename] = f
	}
	conf := types.Config{
		Importer:  imp,
		Sizes:     sizes,
		GoVersion: goVersion,
		Error: func(err error) {
			var te types.Error
			if !errors.As(err, &te) {
				return
			}
			pos := fset.Position(te.Pos)
			msg := te.Msg
			// The compiler's note on a language-version error
			// (cmd/compile/internal/noder/irgen.go).
			if versionErrorRx.MatchString(msg) {
				if f := byName[pos.Filename]; f != nil && f.GoVersion != "" && f.GoVersion == info.FileVersions[f] {
					msg = fmt.Sprintf("%s (file declares //go:build %s)", msg, f.GoVersion)
				} else {
					msg = fmt.Sprintf("%s (-lang was set to %s; check go.mod)", msg, goVersion)
				}
			}
			diags.add(pos, msg)
		},
	}
	pkg, err := conf.Check(path, fset, asts, info)
	return pkg, diags.lines(), err
}

// versionErrorRx matches a language-version error, as the compiler does.
var versionErrorRx = regexp.MustCompile(`requires go[0-9]+\.[0-9]+ or later`)

// compilerErrors accumulates diagnostics the way the compiler reports them
// (cmd/compile/internal/base, ErrorfAt and FlushErrors): one syntax error per
// line, one of equal errors on a line, a stop at the tenth with "too many
// errors", sorted by position (file order, then line and column) and with
// exact repeats dropped.
type compilerErrors struct {
	absDir    string
	fileIndex map[string]int
	msgs      []compilerMsg
	n         int
	tooMany   string
	lastSyn   token.Position
	lastOther token.Position
	lastMsg   string
}

type compilerMsg struct {
	pos  token.Position
	line string
}

func newCompilerErrors(absDir string, files []parsedFile) *compilerErrors {
	c := &compilerErrors{absDir: absDir, fileIndex: map[string]int{}}
	for i, f := range files {
		c.fileIndex[f.path] = i
	}
	return c
}

func sameLine(a, b token.Position) bool { return a.Filename == b.Filename && a.Line == b.Line }

func (c *compilerErrors) add(pos token.Position, msg string) {
	if c.tooMany != "" {
		return // the compiler has exited
	}
	if strings.HasPrefix(msg, "syntax error") {
		if c.lastSyn.Line > 0 && sameLine(c.lastSyn, pos) {
			return
		}
		c.lastSyn = pos
	} else {
		if c.lastOther.Line > 0 && sameLine(c.lastOther, pos) && c.lastMsg == msg {
			return
		}
		c.lastOther, c.lastMsg = pos, msg
	}
	c.msgs = append(c.msgs, compilerMsg{pos: pos, line: compilerPos(c.absDir, pos) + ": " + msg})
	c.n++
	if c.n >= maxCompilerErrors {
		c.tooMany = compilerPos(c.absDir, pos) + ": too many errors"
	}
}

func (c *compilerErrors) lines() []string {
	sort.SliceStable(c.msgs, func(i, j int) bool {
		a, b := c.msgs[i].pos, c.msgs[j].pos
		if a.Filename != b.Filename {
			return c.fileIndex[a.Filename] < c.fileIndex[b.Filename]
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Column < b.Column
	})
	var out []string
	for i, m := range c.msgs {
		if i == 0 || m.line != c.msgs[i-1].line {
			out = append(out, m.line)
		}
	}
	if c.tooMany != "" {
		out = append(out, c.tooMany)
	}
	return out
}

// testMainLoadError is the error cmd/go's test-main load reports
// (cmd/go/internal/load/test.go, loadTestFuncs): the first test file, in the
// in-package then the external ones, that does not parse — at its first
// syntax error, its path relative to the project — or that declares a test
// function go test cannot call. nil when there is none.
func testMainLoadError(absDir string, fset *token.FileSet, files []parsedFile) *listedPackageError {
	for _, f := range files {
		if f.err != nil {
			var list scanner.ErrorList
			if errors.As(f.err, &list) && len(list) > 0 {
				pos := list[0].Pos
				if rel, err := filepath.Rel(absDir, pos.Filename); err == nil && filepath.IsLocal(rel) {
					pos.Filename = filepath.ToSlash(rel)
				}
				return &listedPackageError{Pos: pos.String(), Err: list[0].Msg}
			}
			return &listedPackageError{Err: f.err.Error()}
		}
		if msg := testFuncSignatureError(fset, f.file); msg != "" {
			return &listedPackageError{Err: msg}
		}
	}
	return nil
}

// compilerPos renders pos as cmd/go prints a compiler position: relative to
// the project, "./" for a file in the project directory itself.
func compilerPos(absDir string, pos token.Position) string {
	name := pos.Filename
	if rel, err := filepath.Rel(absDir, name); err == nil && filepath.IsLocal(rel) {
		name = filepath.ToSlash(rel)
		if !strings.Contains(name, "/") {
			name = "./" + name
		}
	}
	pos.Filename = name
	return pos.String()
}

// exportImporter imports packages from the export data go list reported.
type exportImporter struct {
	fset    *token.FileSet
	exports *exportIndex
	owner   *listedPackage
	imports map[string]*types.Package
	loaded  map[string]bool
}

func (i *exportImporter) Import(path string) (*types.Package, error) {
	if path == "unsafe" {
		return types.Unsafe, nil
	}
	path = i.owner.resolveImport(path)
	if i.loaded[path] {
		return i.imports[path], nil
	}
	file, data, failure, ok := i.exports.lookup(path)
	switch {
	case !ok:
		return nil, fmt.Errorf("no export data for %s", path)
	case file == "" && data == nil:
		return nil, errors.New(failure)
	case data != nil:
		// gcexportdata.Write's output, which Read takes as it is.
		pkg, err := gcexportdata.Read(bytes.NewReader(data), i.fset, i.imports, path)
		if err != nil {
			return nil, err
		}
		i.loaded[path] = true
		return pkg, nil
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var r io.Reader = bufio.NewReader(f)
	if peek, _ := r.(*bufio.Reader).Peek(len("!<arch>")); string(peek) == "!<arch>" {
		// Through go1.27, go list -export reports the compiler's archive,
		// which only NewReader opens; from go1.28 it reports bare export
		// data, which Read takes as it is.
		r, err = gcexportdata.NewReader(r) //nolint:staticcheck // the archive go list reports through go1.27; go1.28+ never takes this branch
		if err != nil {
			return nil, fmt.Errorf("reading export data for %s: %w", path, err)
		}
	}
	pkg, err := gcexportdata.Read(r, i.fset, i.imports, path)
	if err != nil {
		return nil, err
	}
	i.loaded[path] = true
	return pkg, nil
}

// testFuncSignatureError is cmd/go's test-main load check of one file
// (cmd/go/internal/load/test.go, testFuncs.load and checkTestFunc): its first
// Test, Benchmark, Fuzz or TestMain function whose signature go test cannot
// call, as cmd/go reports it.
func testFuncSignatureError(fset *token.FileSet, f *ast.File) string {
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil {
			continue
		}
		name := fn.Name.String()
		var arg string
		switch {
		case name == "TestMain":
			if isTestFuncShape(fn, "T") {
				continue
			}
			arg = "M"
		case isTestName(name, "Test"):
			arg = "T"
		case isTestName(name, "Benchmark"):
			arg = "B"
		case isTestName(name, "Fuzz"):
			arg = "F"
		default:
			continue
		}
		var why string
		if !isTestFuncShape(fn, arg) {
			why = fmt.Sprintf("must be: func %s(%s *testing.%s)", name, strings.ToLower(arg), arg)
		}
		if fn.Type.TypeParams.NumFields() > 0 {
			why = "test functions cannot have type parameters"
		}
		if why != "" {
			return fmt.Sprintf("%s: wrong signature for %s, %s", fset.Position(fn.Pos()), name, why)
		}
	}
	return ""
}

// isTestFuncShape is cmd/go's isTestFunc: one unnamed-or-single-named
// parameter of type *arg or *x.arg, and no results.
func isTestFuncShape(fn *ast.FuncDecl, arg string) bool {
	if fn.Type.Results != nil && len(fn.Type.Results.List) > 0 ||
		fn.Type.Params.List == nil ||
		len(fn.Type.Params.List) != 1 ||
		len(fn.Type.Params.List[0].Names) > 1 {
		return false
	}
	ptr, ok := fn.Type.Params.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	if name, ok := ptr.X.(*ast.Ident); ok && name.Name == arg {
		return true
	}
	if sel, ok := ptr.X.(*ast.SelectorExpr); ok && sel.Sel.Name == arg {
		return true
	}
	return false
}

// isTestName is cmd/go's isTest: name is prefix, or prefix followed by a
// character that is not a lower-case letter.
func isTestName(name, prefix string) bool {
	if !strings.HasPrefix(name, prefix) {
		return false
	}
	if len(name) == len(prefix) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(name[len(prefix):])
	return !unicode.IsLower(r)
}
