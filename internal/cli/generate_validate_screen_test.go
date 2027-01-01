// File: internal/cli/generate_validate_screen_test.go
//
// The validate step type-checks the project's packages the build cache does
// not hold instead of compiling them into it (generate_validate_screen.go).
// These pin that it never compiles them on a passing tree, that the checks
// downstream of it (the test type check) still see their types, and that any
// tree it cannot pass is compiled and reported by the compiler, as before.

package cli

import (
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// staleValidateFixture is writeValidateFixture with every Go file made
// unique, so no build cache holds any package of the project yet.
func staleValidateFixture(t *testing.T, files map[string]string) string {
	t.Helper()
	nonce := fmt.Sprintf("\n// nonce %s %s\n", t.Name(), time.Now().Format(time.RFC3339Nano))
	all := map[string]string{
		"lib.go": "package validateapp\n\nfunc F() int { return 1 }\n",
	}
	for k, v := range files {
		all[k] = v
	}
	for k, v := range all {
		if strings.HasSuffix(k, ".go") {
			all[k] = v + nonce
		}
	}
	return writeValidateFixture(t, all)
}

// TestScreenTree_PassingTreeCompilesNoProjectPackage: on a tree whose
// packages the cache does not hold, a passing validate compiles none of
// them — every compiling go list names only outside packages — and still
// type-checks the tests against their types, including an external test
// reaching the package under test through a package that imports it.
func TestScreenTree_PassingTreeCompilesNoProjectPackage(t *testing.T) {
	if testing.Short() {
		t.Skip("lists and compiles a temp module with the real toolchain; full mode only")
	}
	logPath := recordGoCalls(t)
	dir := staleValidateFixture(t, map[string]string{
		"lib.go": "package validateapp\n\nimport \"context\"\n\ntype T struct{ n int }\n\nfunc F() int { return 1 }\n\nfunc Use(t T) int { return t.n }\n\n" +
			"func WithCtx(ctx context.Context) context.Context { return ctx }\n",
		"lib_test.go": "package validateapp\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) { _ = F() }\n",
		"q/q.go":      "package q\n\nimport \"example.com/validateapp\"\n\nfunc Make() validateapp.T { return validateapp.T{} }\n",
		"lib_ext_test.go": "package validateapp_test\n\nimport (\n\t\"context\"\n\t\"testing\"\n\n\t\"example.com/validateapp\"\n\t\"example.com/validateapp/q\"\n)\n\n" +
			"func TestExt(t *testing.T) {\n\t_ = validateapp.Use(q.Make())\n\t_ = validateapp.WithCtx(context.Background())\n}\n",
		"assets/a.go":    "package assets\n\nimport \"embed\"\n\n//go:embed one.txt\nvar One string\n\n//go:embed dir\nvar Dir embed.FS\n",
		"assets/one.txt": "one\n",
		"assets/dir/x":   "x\n",
		"cmd/app/main.go": "package main\n\nimport (\n\t\"fmt\"\n\n\t\"example.com/validateapp/assets\"\n\t\"example.com/validateapp/q\"\n)\n\n" +
			"func main() { fmt.Println(q.Make(), assets.One) }\n",
	})

	pkgs, err := screenTree(dir, testCheckFields, nil, nil)
	if err != nil {
		t.Fatalf("screenTree: %v", err)
	}
	if pkgs == nil {
		t.Fatal("a tree that compiles must pass the screen")
	}
	for _, p := range pkgs {
		if strings.HasPrefix(p.ImportPath, "example.com/validateapp") && p.exportData == nil {
			t.Errorf("%s was not type-checked (Stale=%v, Export=%q)", p.ImportPath, p.Stale, p.Export)
		}
	}

	rep := typeCheckedTestFiles(t, dir)
	if rep.Build != "" || len(rep.TestFiles) != 0 {
		t.Fatalf("a tree go test compiles must validate clean; build %q, tests %q", rep.Build, rep.TestFiles)
	}
	for _, c := range readGoCalls(t, logPath) {
		args := strings.Fields(c)
		if !slices.Contains(args, "-export") {
			continue
		}
		if slices.Contains(args, "./...") || strings.Contains(c, "example.com/validateapp") {
			t.Errorf("validation compiled the project's own packages: `go %s`", c)
		}
	}
}

// TestScreenTree_FailuresAreTheCompilersReport: a tree the screen cannot
// pass is compiled whole, so what the validate reports is exactly what the
// compiler reports — a type error, and the errors only the compiler finds.
func TestScreenTree_FailuresAreTheCompilersReport(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles temp modules with the real toolchain; full mode only")
	}
	cases := map[string]struct {
		files map[string]string
		want  string
	}{
		"type error in a dependency": {
			files: map[string]string{
				"dep/d.go": "package dep\n\nfunc G() int { return \"s\" }\n",
				"use.go":   "package validateapp\n\nimport \"example.com/validateapp/dep\"\n\nvar _ = dep.G()\n",
			},
			want: "dep/d.go:3:23: cannot use \"s\"",
		},
		"function without a body": {
			files: map[string]string{"body.go": "package validateapp\n\nfunc H() int\n"},
			want:  "missing function body",
		},
		"go:embed without importing embed": {
			files: map[string]string{
				"e/e.go":   "package e\n\n//go:embed x.txt\nvar s string\n",
				"e/x.txt":  "x\n",
				"e/use.go": "package e\n\nvar _ = s\n",
			},
			want: "go:embed requires import",
		},
		"go:embed into a type the compiler refuses": {
			files: map[string]string{
				"e/e.go":  "package e\n\nimport _ \"embed\"\n\n//go:embed x.txt\nvar n int\n",
				"e/x.txt": "x\n",
			},
			want: "go:embed cannot apply to var of type int",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir := staleValidateFixture(t, tc.files)
			pkgs, err := screenTree(dir, testCheckFields, nil, nil)
			if err != nil {
				t.Fatalf("screenTree: %v", err)
			}
			if pkgs != nil {
				t.Fatal("the screen passed a tree that does not compile")
			}
			compiled, err := listCompiled(dir, compileFields, nil, nil, "./...")
			if err != nil {
				t.Fatal(err)
			}
			want := classifyCompile(dir, compiled).Build
			if !strings.Contains(want, tc.want) {
				t.Fatalf("fixture check: the compiler reported %q, want it to mention %q", want, tc.want)
			}
			if got := typeCheckedTestFiles(t, dir).Build; got != want {
				t.Errorf("validate reported\n%s\nthe compiler reported\n%s", got, want)
			}
		})
	}
}

func TestCompilerRulesChecked(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "one.txt"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, src string
		want      bool
	}{
		{"plain", "package p\n\nfunc F() {}\n", true},
		{"go:build and go:generate", "//go:build linux\n\n//go:generate echo\npackage p\n", true},
		{"bodyless function", "package p\n\nfunc F()\n", false},
		{"linkname", "package p\n\nimport _ \"unsafe\"\n\n//go:linkname f runtime.f\nfunc f() {}\n", false},
		{"noinline", "package p\n\n//go:noinline\nfunc F() {}\n", false},
		{"embed string of one file", "package p\n\nimport _ \"embed\"\n\n//go:embed one.txt\nvar s string\n", true},
		{"embed FS of a directory", "package p\n\nimport \"embed\"\n\n//go:embed sub one.txt\nvar fs embed.FS\n", true},
		{"embed without the import", "package p\n\n//go:embed one.txt\nvar s string\n", false},
		{"embed string of a directory", "package p\n\nimport _ \"embed\"\n\n//go:embed sub\nvar s string\n", false},
		{"embed string of a glob", "package p\n\nimport _ \"embed\"\n\n//go:embed *.txt\nvar s string\n", false},
		{"embed with an initializer", "package p\n\nimport _ \"embed\"\n\n//go:embed one.txt\nvar s string = \"\"\n", false},
		{"embed into two vars", "package p\n\nimport _ \"embed\"\n\n//go:embed one.txt\nvar s, t string\n", false},
		{"embed inside a function", "package p\n\nimport _ \"embed\"\n\nfunc F() {\n\t//go:embed one.txt\n\tvar s string\n\t_ = s\n}\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := parser.ParseFile(token.NewFileSet(), "p.go", tc.src, parser.ParseComments|parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			if got := compilerRulesChecked(dir, f); got != tc.want {
				t.Errorf("compilerRulesChecked = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCompileRoots(t *testing.T) {
	main := &listedModule{Main: true}
	graph := []*listedPackage{
		{ImportPath: "fmt", Standard: true},
		{ImportPath: "ext/a", Deps: []string{"fmt"}},
		{ImportPath: "m/held", Module: main, Deps: []string{"fmt"}},
		{ImportPath: "m/top", Module: main, Deps: []string{"fmt", "m/held"}},
		{ImportPath: "m/checked", Module: main, Imports: []string{"ext/a", "m/held", "aliased"},
			ImportMap: map[string]string{"aliased": "fmt"}, Deps: []string{"ext/a", "fmt", "m/held"}},
	}
	byPath := map[string]*listedPackage{}
	for _, p := range graph {
		byPath[p.ImportPath] = p
	}
	got := compileRoots(graph, byPath, map[string]bool{"m/checked": true})
	// m/held is compiled through m/top, fmt through ext/a.
	if want := []string{"ext/a", "m/top"}; !slices.Equal(got, want) {
		t.Errorf("compileRoots = %q, want %q", got, want)
	}
}

func TestChunkListArgs(t *testing.T) {
	got := chunkListArgs([]string{"aaaa", "bb", "cc", "dddddddd", "e"}, 8)
	want := [][]string{{"aaaa", "bb"}, {"cc"}, {"dddddddd"}, {"e"}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("chunkListArgs = %q, want %q", got, want)
	}
	if got := chunkListArgs(nil, 8); len(got) != 0 {
		t.Errorf("no args must make no chunk, got %q", got)
	}
}

func TestJoinListFields(t *testing.T) {
	if got, want := joinListFields("A,B,Export", "Export,C"), "A,B,Export,C"; got != want {
		t.Errorf("joinListFields = %q, want %q", got, want)
	}
}
