// Copyright (c) 2025 Reliant Labs

package version_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// linkerFlag starts one `-X` that names a package of this module, and
// linkerStamp is the whole of it: the package's directory and the variable.
var (
	linkerFlag  = regexp.MustCompile(`-X\s+['"]?github\.com/reliant-labs/reliant/`)
	linkerStamp = regexp.MustCompile(linkerFlag.String() + `([\w./-]+)\.(\w+)=`)
)

// TestReleaseStampsNameAVariable holds every value a build recipe links into a
// package of this module to a package-level string variable there. The linker
// ignores a -X that names anything else without a word, so a package that
// moves would ship binaries missing the stamp.
func TestReleaseStampsNameAVariable(t *testing.T) {
	t.Parallel()
	root := repoRootFromTest(t)
	for _, name := range []string{".github/workflows/release.yml", "scripts/build-electron.sh", ".goreleaser.yml", "Dockerfile"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			build, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
			if err != nil {
				t.Fatal(err)
			}
			stamps := linkerStamp.FindAllStringSubmatch(string(build), -1)
			// Every flag has to be read: one the pattern misses would go unchecked.
			if n := len(linkerFlag.FindAllString(string(build), -1)); n == 0 || n != len(stamps) {
				t.Fatalf("%s has %d -X flags and %d were read", name, n, len(stamps))
			}
			for _, stamp := range stamps {
				dir, variable := stamp[1], stamp[2]
				if !declaresStringVar(t, filepath.Join(root, filepath.FromSlash(dir)), variable) {
					t.Errorf("%s stamps %s.%s, and that package declares no package-level string variable %s: the linker drops the stamp silently", name, dir, variable, variable)
				}
			}
		})
	}
}

// declaresStringVar reports whether the package in dir declares name as a
// variable the linker can set: a string, with no initializer or a constant one.
func declaresStringVar(t *testing.T, dir, name string) bool {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range parsed.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.VAR {
				continue
			}
			for _, spec := range gen.Specs {
				value := spec.(*ast.ValueSpec)
				for i, id := range value.Names {
					if id.Name == name && settable(value, i) {
						return true
					}
				}
			}
		}
	}
	return false
}

// settable reports whether the i-th variable of value is a string the linker
// can set.
func settable(value *ast.ValueSpec, i int) bool {
	if value.Type != nil {
		typ, ok := value.Type.(*ast.Ident)
		if !ok || typ.Name != "string" {
			return false
		}
	}
	if len(value.Values) == 0 {
		return value.Type != nil
	}
	lit, ok := value.Values[i].(*ast.BasicLit)
	return ok && lit.Kind == token.STRING
}
