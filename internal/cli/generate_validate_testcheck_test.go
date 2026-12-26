// File: internal/cli/generate_validate_testcheck_test.go
//
// The validate step type-checks test variants in process instead of
// compiling them with go list -test (generate_validate_testcheck.go). These
// pin that it reaches the verdicts the compiler reached: the same diagnostics
// for the same broken tests, the same split by ownership, and no -test
// compile of a package the type checker can check.

package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// goListTestFiles is the verdict the validate step reached before: the test
// diagnostics of a `go list -e -export -deps -test ./...` compile.
func goListTestFiles(t *testing.T, dir string) []string {
	t.Helper()
	pkgs, err := listCompiled(dir, compileFields, []string{"-test"}, nil, "./...")
	if err != nil {
		t.Fatalf("go list -test: %v", err)
	}
	return classifyCompile(dir, pkgs).TestFiles
}

// typeCheckedTestFiles is the verdict the validate step reaches now.
func typeCheckedTestFiles(t *testing.T, dir string) compileReport {
	t.Helper()
	rep, err := compileTree(dir, true)
	if err != nil {
		t.Fatalf("compileTree: %v", err)
	}
	return rep
}

// TestTestTypeCheck_MatchesTheCompiler runs each broken-test shape through
// both: the type check must report what go list -test reported, line for line.
func TestTestTypeCheck_MatchesTheCompiler(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles temp modules with the real toolchain; full mode only")
	}
	cases := map[string]map[string]string{
		"in-package test type error": {
			"lib_test.go": "package validateapp\n\nvar _ string = F()\n",
		},
		"external test type error in a subpackage": {
			"sub/s.go":      "package sub\n\nfunc G() int { return 1 }\n",
			"sub/s_test.go": "package sub_test\n\nimport \"example.com/validateapp/sub\"\n\nvar _ = sub.Nope\n",
		},
		"wrong test signature": {
			"lib_test.go": "package validateapp\n\nimport \"testing\"\n\nfunc TestF(t *testing.T, n int) {}\n",
		},
		"unused import and variable": {
			"lib_test.go": "package validateapp\n\nimport \"strings\"\n\nfunc h() { x := 1 }\n",
		},
		"test-only dependency misused": {
			"lib_test.go": "package validateapp\n\nimport \"net/http/httptest\"\n\nvar _ int = httptest.NewRecorder()\n",
		},
		"external test over a broken in-package test": {
			"lib_test.go":     "package validateapp\n\nvar _ string = F()\n",
			"lib_ext_test.go": "package validateapp_test\n\nimport \"example.com/validateapp\"\n\nvar _ string = validateapp.F()\n",
		},
		"syntax error in a test": {
			"lib_test.go": "package validateapp\n\nfunc broken( {\n",
		},
		"more errors than the compiler reports": {
			"lib_test.go": "package validateapp\n\n" + strings.Repeat("var _ string = F()\n", 14),
		},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			dir := writeValidateFixture(t, files)
			want := goListTestFiles(t, dir)
			got := typeCheckedTestFiles(t, dir).TestFiles
			if len(want) == 0 {
				t.Fatal("the fixture is meant to break a test, but go list -test reported nothing")
			}
			if name == "syntax error in a test" {
				// The parser words a syntax error its own way; what must
				// match is where it is.
				want, got = diagnosticPositions(want), diagnosticPositions(got)
			}
			if !slices.Equal(got, want) {
				t.Errorf("type check reported\n  %q\ngo list -test reported\n  %q", got, want)
			}
		})
	}
}

// diagnosticPositions reduces diagnostics to their file:line.
func diagnosticPositions(diags []string) []string {
	var out []string
	for _, d := range diags {
		parts := strings.SplitN(d, ":", 3)
		if len(parts) >= 2 {
			out = append(out, parts[0]+":"+parts[1])
		}
	}
	return out
}

// TestTestTypeCheck_ValidTestsPass: what compiles under go test type-checks
// clean, including the shapes the compiler handles by recompiling — an
// external test that reaches the package under test through a dependency
// that imports it, in-package test exports (export_test.go), and a
// dependency's type passed between the variant and the external test.
func TestTestTypeCheck_ValidTestsPass(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles a temp module with the real toolchain; full mode only")
	}
	dir := writeValidateFixture(t, map[string]string{
		"lib.go": "package validateapp\n\nimport \"context\"\n\ntype T struct{ n int }\n\nfunc F() int { return 1 }\n\nfunc Use(t T) int { return t.n }\n\n" +
			"func internal() int { return 2 }\n\nfunc WithCtx(ctx context.Context) context.Context { return ctx }\n",
		// in-package test exports for the external test
		"export_test.go": "package validateapp\n\nvar Internal = internal\n",
		"lib_test.go":    "package validateapp\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) { _ = F() }\n\nfunc TestMain(m *testing.M) { m.Run() }\n",
		// q imports the package under test; the external test uses a T that
		// reaches it through q.
		"q/q.go": "package q\n\nimport \"example.com/validateapp\"\n\nfunc Make() validateapp.T { return validateapp.T{} }\n",
		"lib_ext_test.go": "package validateapp_test\n\nimport (\n\t\"context\"\n\t\"net/http/httptest\"\n\t\"testing\"\n\n" +
			"\t\"example.com/validateapp\"\n\t\"example.com/validateapp/q\"\n)\n\n" +
			"func TestExt(t *testing.T) {\n\t_ = validateapp.Use(q.Make()) + validateapp.Internal()\n\t_ = httptest.NewRecorder()\n" +
			// a dependency's type crossing from the in-package variant into
			// the external test: one importer, one "context" package
			"\t_ = validateapp.WithCtx(context.Background())\n}\n\nfunc BenchmarkX(b *testing.B) {}\n\nfunc FuzzX(f *testing.F) {}\n",
		// build constraints: an excluded test file is not checked
		"other_test.go": "//go:build ignore\n\npackage validateapp\n\nvar _ string = 1\n",
		// generics need the module's language version
		"gen_test.go": "package validateapp\n\nfunc first[S ~[]E, E any](s S) E { return s[0] }\n\nvar _ = first([]int{1})\n",
	})
	rep := typeCheckedTestFiles(t, dir)
	if rep.Build != "" || len(rep.TestFiles) != 0 {
		t.Fatalf("a tree go test compiles must type-check clean; build %q, tests %q", rep.Build, rep.TestFiles)
	}
	if want := goListTestFiles(t, dir); len(want) != 0 {
		t.Fatalf("fixture check: go list -test says it does not compile: %q", want)
	}
}

// TestTestTypeCheck_FailedImportFailsTheTest: a test whose import cannot be
// loaded (a test-only dependency that does not compile, or does not exist)
// never type-checks clean. go/types reports the importer's error through
// Config.Error as a types.Error ("could not import …"), so it is a test
// diagnostic like any other.
func TestTestTypeCheck_FailedImportFailsTheTest(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles temp modules with the real toolchain; full mode only")
	}
	cases := map[string]map[string]string{
		"test-only dependency that does not compile": {
			"broken/b.go": "package broken\n\nvar X int = \"s\"\n",
			"lib_test.go": "package validateapp\n\nimport \"example.com/validateapp/broken\"\n\nvar _ = broken.X\n",
		},
		"external test over a dependency that does not compile": {
			"broken/b.go":     "package broken\n\nvar X int = \"s\"\n",
			"lib_ext_test.go": "package validateapp_test\n\nimport \"example.com/validateapp/broken\"\n\nvar _ = broken.X\n",
		},
		"test-only dependency that does not exist": {
			"lib_test.go": "package validateapp\n\nimport \"example.com/validateapp/missing\"\n\nvar _ = missing.X\n",
		},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			dir := writeValidateFixture(t, files)
			rep := typeCheckedTestFiles(t, dir)
			if len(rep.TestFiles) != 1 || !strings.Contains(rep.TestFiles[0], "_test.go:3:8: could not import example.com/validateapp/") {
				t.Fatalf("a test whose import fails must report it at the import; build %q, tests %q", rep.Build, rep.TestFiles)
			}
		})
	}
}

// TestTestTypeCheck_OwnershipSplitIsUnchanged: a broken forge-owned test
// (in-package or external) fails the run; a broken user-owned one is the same
// caveat as before.
func TestTestTypeCheck_OwnershipSplitIsUnchanged(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles temp modules with the real toolchain; full mode only")
	}
	broken := "var _ string = validateapp.F()\n"
	for _, tc := range []struct {
		name, rel, body string
		owned           bool
	}{
		{"forge-owned in-package", "helpers_gen_test.go", "package validateapp\n\nvar _ string = F()\n", true},
		{"forge-owned external", "sub/harness_gen_test.go", "package sub_test\n\nimport \"example.com/validateapp\"\n\n" + broken, true},
		{"user-owned external", "sub/mine_test.go", "package sub_test\n\nimport \"example.com/validateapp\"\n\n" + broken, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := tc.body
			if tc.owned {
				body = stampedForgeOwned(t, tc.rel, body)
			}
			dir := writeValidateFixture(t, map[string]string{
				"sub/s.go": "package sub\n",
				tc.rel:     body,
			})
			_, restore := captureStderr(t)
			caveats, err := checkGoBuild(dir)
			restore()
			if tc.owned {
				if err == nil {
					t.Fatal("a broken forge-owned test must fail the run")
				}
				if !strings.Contains(err.Error(), filepath.Base(tc.rel)) {
					t.Errorf("the failure must quote the broken file; got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("a broken user-owned test must not fail the run: %v", err)
			}
			if caveats.UserTestErrors != 1 || caveats.UserTestFiles != 1 || !caveats.any() {
				t.Errorf("caveats = %+v, want one user-owned test error in one file", caveats)
			}
		})
	}
}

// TestTestTypeCheck_NeverCompilesTestVariants pins the cost properties: no go
// invocation of a validate over a tree without cgo carries -test, so no test
// variant is compiled into the build cache, and every compile passes
// -pgo=off, so no package is compiled a second time with a main package's
// profile.
func TestTestTypeCheck_NeverCompilesTestVariants(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles a temp module with the real toolchain; full mode only")
	}
	logPath := recordGoCalls(t)
	dir := writeValidateFixture(t, map[string]string{
		"lib_test.go":     "package validateapp\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) { _ = F() }\n",
		"lib_x_test.go":   "package validateapp_test\n\nimport (\n\t\"testing\"\n\t\"testing/fstest\"\n\n\t\"example.com/validateapp\"\n)\n\nfunc TestX(t *testing.T) { _ = validateapp.F(); _ = fstest.MapFS{} }\n",
		"cmd/app/main.go": "package main\n\nfunc main() {}\n",
	})
	_, restore := captureStderr(t)
	err := runGoBuildValidate(dir)
	restore()
	if err != nil {
		t.Fatalf("a valid tree must validate: %v\n%s", err, errOutputOf(err))
	}
	calls := readGoCalls(t, logPath)
	var compiles int
	for _, c := range calls {
		args := strings.Fields(c)
		if slices.Contains(args, "-test") {
			t.Errorf("validation ran `go %s`: test variants must be type-checked, not compiled", c)
		}
		if slices.Contains(args, "-export") {
			compiles++
			// A main package's default.pgo would otherwise compile its
			// whole dependency graph a second time (noPGO).
			if !slices.Contains(args, "-pgo=off") {
				t.Errorf("validation compiled with `go %s`: every compile check must pass -pgo=off", c)
			}
		}
	}
	if compiles == 0 {
		t.Errorf("no compiling go list was recorded, so this proves nothing; calls:\n%s", strings.Join(calls, "\n"))
	}
}

// TestTestTypeCheck_CgoPackageFallsBackToTheCompiler: the type checker cannot
// run cgo, so a cgo package's tests are compiled as before, and still judged.
func TestTestTypeCheck_CgoPackageFallsBackToTheCompiler(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles a temp cgo module with the real toolchain; full mode only")
	}
	if out, err := exec.Command("go", "env", "CGO_ENABLED").Output(); err != nil || strings.TrimSpace(string(out)) != "1" {
		t.Skip("cgo is not enabled on this host (needs a C compiler)")
	}
	logPath := recordGoCalls(t)
	dir := writeValidateFixture(t, map[string]string{
		"c/c.go":      "package c\n\n// int one(void) { return 1; }\nimport \"C\"\n\nfunc One() int { return int(C.one()) }\n",
		"c/c_test.go": "package c\n\nvar _ string = One()\n",
	})
	rep := typeCheckedTestFiles(t, dir)
	if len(rep.TestFiles) != 1 || !strings.Contains(rep.TestFiles[0], "c/c_test.go:3:16") {
		t.Errorf("the cgo package's broken test must still be reported; got %q", rep.TestFiles)
	}
	var compiled bool
	for _, c := range readGoCalls(t, logPath) {
		if slices.Contains(strings.Fields(c), "-test") && strings.Contains(c, "example.com/validateapp/c") {
			compiled = true
		}
	}
	if !compiled {
		t.Error("the cgo package's test variant must be compiled with go list -test")
	}
}

// recordGoCalls puts a stand-in go on PATH that logs each invocation and
// hands it to the real toolchain, and returns the log's path.
func recordGoCalls(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("stand-in toolchain is a POSIX shell script")
	}
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go toolchain on PATH")
	}
	bin := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "calls.log")
	wrapper := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$FAKE_GO_LOG\"\nexec " + realGo + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_GO_LOG", logPath)
	return logPath
}

func readGoCalls(t *testing.T, logPath string) []string {
	t.Helper()
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("no go invocation was recorded, so this proves nothing: %v", err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}
