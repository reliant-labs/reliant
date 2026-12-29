package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// ─── Only a run's own tool says "a run asked for this resume" ──────────────

// TestOnlyARunsToolMarksAResumeAsARuns: a run continued for a resume marked
// with capacitywake.WithResumeByRun keeps the identity it had, so the mark is
// set in one place, the run tools' ResumeRun, and never from a request.
func TestOnlyARunsToolMarksAResumeAsARuns(t *testing.T) {
	t.Parallel()

	repo := root(t)
	var got []string
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(repo, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			src, err := os.ReadFile(path)
			if err != nil || !strings.Contains(string(src), "WithResumeByRun") {
				return err
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(repo, path)
			for _, decl := range file.Decls {
				name := ""
				if fn, ok := decl.(*ast.FuncDecl); ok {
					if name = fn.Name.Name; name == "WithResumeByRun" {
						continue
					}
				}
				ast.Inspect(decl, func(n ast.Node) bool {
					if x, ok := n.(ast.Expr); ok && lastName(x) == "WithResumeByRun" {
						got = append(got, filepath.ToSlash(rel)+" "+name)
						return false
					}
					return true
				})
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"internal/agentruns/agentruns.go ResumeRun"}; !slices.Equal(got, want) {
		t.Errorf("capacitywake.WithResumeByRun is used in %v, want only %v: a request must not be able to say a run asked", got, want)
	}
}
