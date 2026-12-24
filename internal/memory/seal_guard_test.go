// Copyright (c) 2026 Reliant Labs
package memory_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestOnlyScopeForSeals keeps ScopeFor the only constructor of a ReadScope:
// no production code outside internal/memory calls memscope.Seal (tests may,
// to aim a store query). It reads every file itself, so Go's test cache sees
// each one.
func TestOnlyScopeForSeals(t *testing.T) {
	root := filepath.Join("..", "..")
	var found []string
	for _, dir := range []string{"internal", "cmd", "pkg"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			if strings.HasPrefix(rel, "internal/memory/") && !strings.HasPrefix(rel, "internal/memory/memscope/") &&
				!strings.Contains(strings.TrimPrefix(rel, "internal/memory/"), "/") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if !strings.Contains(string(src), "Seal(") {
				return nil
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Seal" {
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "memscope" {
						found = append(found, fset.Position(call.Pos()).String())
					}
				}
				return true
			})
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	for _, f := range found {
		t.Errorf("memscope.Seal called at %s: build a ReadScope with memory.ScopeFor, which asks internal/authz first", f)
	}
}
