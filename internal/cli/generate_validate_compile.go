package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/forge/internal/goexec"
)

// Validating generated code without linking it.
//
// The validate step asks one question — does the tree compile? — and used to
// answer it with `go build -o /dev/null ./...`. That compiles every package and
// then LINKS every main package, writing each binary to /dev/null. Measured on
// reliant (19 main packages, cgo, so each link is an external gcc/ld run of
// 30-40s): the compiles came from the build cache and the links never do, so
// about 130s of a 258s generate went to producing binaries nobody kept. A
// second pass then loaded the whole tree again through go/packages, type
// checking every dependency from source (~85s), only to typecheck the _test.go
// files `go build` never compiles.
//
// One `go list -e -export -deps ./...` answers the first. -export makes go
// list run the compiler on every package it lists (it reports their export
// data), through the same build cache and action IDs `go build` uses, and go
// list never links: cmd/go skips the link action under list. With -e a
// package's compile error lands in its JSON Error field and propagates to
// every dependent's DepsErrors, so nothing has to be scraped from stderr.
//
// That list compiles, into the build cache, every package the cache does not
// hold yet. A tree that passes is screened first (generate_validate_screen.go):
// the project's packages the cache lacks are type-checked in process instead,
// and only a tree the screen cannot pass is compiled whole, as above.
//
// The _test.go files are type-checked in process instead
// (generate_validate_testcheck.go), against the export data that list just
// produced. They used to be compiled by the same go list with -test, and the
// test variants were 70% of what a validate wrote into the build cache:
// measured on reliant, after an export change in internal/db, 1.1 GB for the
// packages and 2.6 GB for their test variants, per distinct tree. A type
// check writes nothing there.
//
// What only the linker reports, and how each is covered:
//
//   - a main package with no func main ("function main is undeclared in the
//     main package"): checked here, by parsing each main package's files.
//   - push-linkname violations, duplicate C or assembly symbols, an assembly
//     declaration with no body: none of them can come from Go source forge
//     generates, and catching them is exactly the link this stopped paying for.

// noPGO turns profile-guided optimization off for every compile check. Under
// the default -pgo=auto, a main package with a default.pgo has its whole
// dependency graph listed and compiled a second time with the profile
// ("pkg [example.com/cmd/app]"): on reliant, whose cmd/reliant has one, 3104
// more packages and about 3.9 GiB of build cache per distinct tree. A profile
// changes how code is optimized, never whether it compiles, so the check
// compiles each package once, as `go test` builds it.
const noPGO = "-pgo=off"

// compileFields are the `go list -json` fields compileTree reads.
const compileFields = "ImportPath,Name,Dir,ForTest,DepOnly,GoFiles,CgoFiles,Deps,Error,DepsErrors"

// listedPackage is one package from `go list -json`. Only the JSON decoder
// in compileTree writes it; the tags name cmd/go's field spellings, which
// are the wire contract (and keep compileFields and this struct readable
// side by side).
type listedPackage struct {
	ImportPath string                `json:"ImportPath"`
	Name       string                `json:"Name"`
	Dir        string                `json:"Dir"`
	ForTest    string                `json:"ForTest"`
	DepOnly    bool                  `json:"DepOnly"`
	GoFiles    []string              `json:"GoFiles"`
	CgoFiles   []string              `json:"CgoFiles"`
	Deps       []string              `json:"Deps"`
	Error      *listedPackageError   `json:"Error"`
	DepsErrors []*listedPackageError `json:"DepsErrors"`

	// The fields below are listed only for the test type check
	// (testCheckFields).
	Export       string            `json:"Export"`
	TestGoFiles  []string          `json:"TestGoFiles"`
	XTestGoFiles []string          `json:"XTestGoFiles"`
	TestImports  []string          `json:"TestImports"`
	XTestImports []string          `json:"XTestImports"`
	ImportMap    map[string]string `json:"ImportMap"`
	Module       *listedModule     `json:"Module"`

	// The fields below are listed only to screen the tree (screenFields,
	// generate_validate_screen.go).
	Stale        bool     `json:"Stale"`
	Standard     bool     `json:"Standard"`
	Imports      []string `json:"Imports"`
	SFiles       []string `json:"SFiles"`
	CFiles       []string `json:"CFiles"`
	CXXFiles     []string `json:"CXXFiles"`
	MFiles       []string `json:"MFiles"`
	FFiles       []string `json:"FFiles"`
	SwigFiles    []string `json:"SwigFiles"`
	SwigCXXFiles []string `json:"SwigCXXFiles"`

	// exportData is the export data the screen wrote for a package it
	// type-checked instead of compiling. go list never sets it.
	exportData []byte
}

// listedModule is the part of cmd/go's Module the test type check reads.
type listedModule struct {
	GoVersion string `json:"GoVersion"`
	Main      bool   `json:"Main"`
}

// checked reports whether p has export data: compiled by go list, or
// type-checked by the screen.
func (p *listedPackage) checked() bool { return p.Export != "" || p.exportData != nil }

// listedPackageError is cmd/go's PackageError as `go list -json` renders it.
type listedPackageError struct {
	ImportStack []string `json:"ImportStack"`
	Pos         string   `json:"Pos"`
	Err         string   `json:"Err"`
}

// text renders the error the way `go build` prints it: compiler output
// already carries its `# package` header and file:line:col lines; a load
// error is its position (or its import chain) and its message.
func (e *listedPackageError) text() string {
	msg := strings.TrimRight(e.Err, "\n")
	switch {
	case strings.HasPrefix(msg, "# "):
		return msg
	case e.Pos != "":
		return e.Pos + ": " + msg
	case len(e.ImportStack) > 0:
		return "package " + strings.Join(e.ImportStack, "\n\timports ") + ": " + msg
	}
	return msg
}

// testBuild reports whether p belongs to a test build: a package recompiled
// with its _test.go files, an external _test package, or the generated test
// main.
func (p *listedPackage) testBuild() bool {
	return p.ForTest != "" || strings.HasSuffix(p.ImportPath, ".test")
}

// compileReport is what compiling the tree found.
type compileReport struct {
	// Build is what `go build ./...` would have reported, in the order go
	// list met it (dependencies first, so the root cause leads). Empty means
	// every non-test package compiles.
	Build string
	// Blocked are project packages cmd/go skipped after a dependency error.
	Blocked []string
	// TestFiles are the diagnostics from the test builds that cite a
	// _test.go file, each with its continuation lines. Diagnostics that cite
	// non-test files are the Build's, reported there.
	TestFiles []string
}

// listFailure is `go list` itself failing (a non-zero exit even under -e): an
// unreadable go.mod, a toolchain that cannot run. It says nothing about the
// code, so callers fall back to the `go build` it replaced, whose report of
// the same problem is the one users know.
type listFailure struct {
	stderr string
	err    error
}

func (e *listFailure) Error() string {
	return fmt.Sprintf("go list: %v: %s", e.err, strings.TrimSpace(e.stderr))
}

// compileTree compiles every package under projectDir without linking
// anything and, with tests, type-checks the test variant of each.
func compileTree(projectDir string, tests bool) (compileReport, error) {
	return compileTreeWith(projectDir, tests, nil, nil)
}

// compileTreeWith is compileTree with extra go flags (before the package
// pattern) and extra environment.
func compileTreeWith(projectDir string, tests bool, flags, env []string) (compileReport, error) {
	rep, _, err := compileTreePackages(projectDir, tests, flags, env)
	return rep, err
}

// compileTreePackages is compileTreeWith that also returns every package go
// list reported, for a caller that attributes the failures (validate
// scope, generate_validate_scope.go).
//
// The test variants it reports are the ones with an error, built by
// checkTestVariants in go list's shape (ForTest set, the diagnostics in
// Error), so classifyCompile reads them as it read go list -test's.
//
// The tree is screened first (screenTree): the project's packages the build
// cache does not hold are type-checked in process instead of compiled into
// it. Only a tree the screen cannot pass — a load error, a type error, a
// shape the type checker does not cover — is compiled whole, as before, so
// every failure is the compiler's report.
func compileTreePackages(projectDir string, tests bool, flags, env []string) (compileReport, []*listedPackage, error) {
	fields := compileFields
	if tests {
		fields = testCheckFields
	}
	pkgs, err := screenTree(projectDir, fields, flags, env)
	if err != nil {
		return compileReport{}, nil, err
	}
	if pkgs == nil {
		pkgs, err = listCompiled(projectDir, fields, flags, env, "./...")
		if err != nil {
			return compileReport{}, nil, err
		}
	}
	if tests {
		variants, err := checkTestVariants(projectDir, pkgs, flags, env)
		if err != nil {
			return compileReport{}, nil, err
		}
		pkgs = append(pkgs, variants...)
	}
	return classifyCompile(projectDir, pkgs), pkgs, nil
}

// listCompiled runs `go list -e -export -deps -json=<fields>` with flags over
// patterns in projectDir and decodes every package it reports.
func listCompiled(projectDir, fields string, flags, env []string, patterns ...string) ([]*listedPackage, error) {
	return listPackages(projectDir, true, fields, flags, env, patterns...)
}

// listPackages is listCompiled, compiling (-export) only when export is set:
// without it go list loads the packages and compiles nothing.
func listPackages(projectDir string, export bool, fields string, flags, env []string, patterns ...string) ([]*listedPackage, error) {
	args := []string{"list", "-e"}
	if export {
		args = append(args, "-export")
	}
	args = append(args, "-deps", noPGO, "-json="+fields)
	args = append(args, flags...)
	args = append(args, patterns...)
	cmd := exec.Command("go", args...)
	cmd.Dir = projectDir
	// Never the caller's -mod=mod: see goexec.Env. -trimpath, so the
	// compile reuses the build cache a sibling worktree, the checkout this
	// scratch copy came from or the last verify-generated filled: see
	// goexec.WithTrimpath.
	cmd.Env = goexec.CheckEnv(env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	// go list -e repeats some load errors on stderr; the JSON carries them
	// all, so stderr is kept only to explain a failure of go list itself.
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, &listFailure{stderr: stderr.String(), err: err}
	}
	var pkgs []*listedPackage
	dec := json.NewDecoder(&stdout)
	for {
		p := new(listedPackage)
		if err := dec.Decode(p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, &listFailure{stderr: stderr.String(), err: fmt.Errorf("decode go list output: %w", err)}
		}
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}

// classifyCompile splits go list's verdict into the non-test build and the
// test builds.
//
// The non-test build is judged by the packages ./... names (not the
// dependencies, not test variants): each one's own Error and its DepsErrors.
// DepsErrors is transitive, so a broken dependency reaches every root that
// imports it, and an error that only a test import reaches never does.
//
// Everything else that failed belongs to a test build. Only the lines citing
// a _test.go file are kept: a non-test file failing in a test variant fails
// in its non-test build too, which reported it already; a test-only load
// problem with no file to cite is go test's to report, and was never this
// step's.
func classifyCompile(projectDir string, pkgs []*listedPackage) compileReport {
	var (
		build []string
		seen  = map[string]bool{}
	)
	for _, p := range pkgs {
		if p.DepOnly || p.testBuild() {
			continue
		}
		for _, e := range p.errors() {
			if t := e.text(); !seen[t] {
				seen[t] = true
				build = append(build, t)
			}
		}
		if p.Error == nil && len(p.DepsErrors) == 0 && p.Name == "main" {
			if t := missingMainFunc(projectDir, p); t != "" && !seen[t] {
				seen[t] = true
				build = append(build, t)
			}
		}
	}

	var testFiles []string
	for _, p := range pkgs {
		for _, e := range p.errors() {
			t := e.text()
			if seen[t] {
				continue
			}
			seen[t] = true
			testFiles = append(testFiles, testFileDiagnostics(t)...)
		}
	}

	rep := compileReport{TestFiles: testFiles}
	if len(build) > 0 {
		rep.Build = strings.Join(build, "\n") + "\n"
		if absDir, err := filepath.Abs(projectDir); err == nil {
			rep.Blocked = blockedBuildPackages(absDir, pkgs)
		}
	}
	return rep
}

// errors returns the package's own error followed by its dependencies'.
func (p *listedPackage) errors() []*listedPackageError {
	var out []*listedPackageError
	if p.Error != nil {
		out = append(out, p.Error)
	}
	for _, e := range p.DepsErrors {
		if e != nil {
			out = append(out, e)
		}
	}
	return out
}

// testFileDiagnostics returns each diagnostic in output that cites a _test.go
// file, with the indented continuation lines (have/want, and the like) that
// follow it.
func testFileDiagnostics(output string) []string {
	var (
		out     []string
		current []string
	)
	flush := func() {
		if len(current) > 0 {
			out = append(out, strings.Join(current, "\n"))
			current = nil
		}
	}
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			if len(current) > 0 {
				current = append(current, line)
			}
			continue
		}
		flush()
		if strings.HasSuffix(errorLineFile(line), "_test.go") {
			current = []string{strings.TrimSpace(line)}
		}
	}
	flush()
	return out
}

// missingMainFunc reports a main package that declares no func main — the one
// error `go build` reports from the linker that a forge generator could
// plausibly cause. It names the package's first file so the line carries a
// coordinate the failure report can quote and classify. "" when main exists,
// or when the files cannot be read (the compiler, which just read them, is
// the authority on unreadable source).
func missingMainFunc(projectDir string, p *listedPackage) string {
	files := append(append([]string(nil), p.GoFiles...), p.CgoFiles...)
	if len(files) == 0 {
		return ""
	}
	fset := token.NewFileSet()
	for _, name := range files {
		f, err := parser.ParseFile(fset, filepath.Join(p.Dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			return ""
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "main" {
				return ""
			}
		}
	}
	cite := filepath.Join(p.Dir, files[0])
	if rel, err := filepath.Rel(projectDir, cite); err == nil && !strings.HasPrefix(rel, "..") {
		cite = rel
	}
	return fmt.Sprintf("# %s\n%s: function main is undeclared in the main package", p.ImportPath, filepath.ToSlash(cite))
}

// goBuildFallback runs the `go build` compileTree replaced, for when go list
// itself could not run. It returns the build's captured stderr and its error.
// os.DevNull: a compile check must never write a binary into the project (a
// lone main package in ./echo once failed validation with `build output
// "echo" already exists and is a directory`).
func goBuildFallback(projectDir string, stream io.Writer) (string, error) {
	cmd := exec.Command("go", "build", "-o", os.DevNull, "./...")
	cmd.Dir = projectDir
	cmd.Env = goexec.CheckEnv()
	var out strings.Builder
	if stream != nil {
		cmd.Stdout = stream
		cmd.Stderr = io.MultiWriter(stream, &out)
	} else {
		cmd.Stdout = &out
		cmd.Stderr = &out
	}
	err := cmd.Run()
	return out.String(), err
}
