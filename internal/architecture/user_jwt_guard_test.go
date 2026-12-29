package architecture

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

// ─── A session is read with auth.SessionFor ────────────────────────────────
//
// auth.GetUserJWT answers with the latest session this process holds for a
// user, whoever left it there. An unattended run must act with its own session
// or none (auth.WithRunSession), which only auth.SessionFor, reading the
// caller's context, can honour.

func TestUserSessionIsReadThroughSessionFor(t *testing.T) {
	t.Parallel()

	repo := root(t)
	for _, top := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(repo, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(repo, path)
			if d.IsDir() {
				if rel == filepath.Join("internal", "auth") {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if !strings.Contains(string(src), "GetUserJWT") {
				return nil
			}
			// Parse, so a comment naming it is not a use of it.
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok && id.Name == "GetUserJWT" {
					t.Errorf("%s:%d reads auth.GetUserJWT, which may answer an unattended run with a session "+
						"another run of its owner left in this process. Read auth.SessionFor(ctx, userID).",
						rel, fset.Position(id.Pos()).Line)
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", top, err)
		}
	}
}
