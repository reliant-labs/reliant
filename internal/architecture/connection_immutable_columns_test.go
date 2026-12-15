package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// connections.allowed_hosts and connections.access_mode are written when a
// connection is created and never again: the hosts a credential was pinned to
// are the hosts it keeps, and a connection does not move between access modes
// by any code path (only an operator, by hand, restores "owner").
//
// The schema marks both forge:immutable, which keeps the generated full-row
// update off them, but a masked or set-based update can still name them:
// UpdateConnectionMasked(row, ["access_mode"]) rewrites access_mode, and
// allowed_hosts is out of reach of it only through a defect in the generated
// array encoding. So no hand-written code may reach a writer of them. There is
// no database trigger on purpose: the manual roll-forward to "owner" must keep
// working.
//
// connection_repo_ext.go alone may name the two column constants, for reads
// (its create and reauthorize paths build the row); a column constant as the
// argument of a Set is a write and fails everywhere.
func TestConnectionHostsAndModeAreNeverWritten(t *testing.T) {
	t.Parallel()

	repo := root(t)
	banned := map[string]bool{
		"UpdateConnectionMasked": true,
		"UpdateConnectionWhere":  true,
	}
	columns := map[string]bool{
		"ConnectionFieldAccessMode":   true,
		"ConnectionFieldAllowedHosts": true,
	}
	setters := map[string]bool{"Set": true, "SetColumn": true}
	updatesColumn := regexp.MustCompile(`(?is)\bupdate\b.*\b(access_mode|allowed_hosts)\b`)
	const readsAllowedIn = "internal/store/connection_repo_ext.go"

	fset := token.NewFileSet()
	err := filepath.WalkDir(filepath.Join(repo, "internal"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, "_gen.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution|parser.ParseComments)
		if err != nil {
			return err
		}
		for _, cg := range file.Comments {
			if strings.Contains(cg.Text(), "Code generated") && cg.Pos() < file.Package {
				return nil
			}
		}
		rel, _ := filepath.Rel(repo, path)
		rel = filepath.ToSlash(rel)
		report := func(pos token.Pos, what string) {
			t.Errorf("%s:%d %s. connections.allowed_hosts and access_mode are written once, at creation, and never updated (see this test's doc comment).", rel, fset.Position(pos).Line, what)
		}

		var walk func(n ast.Node, inSetter bool)
		walk = func(n ast.Node, inSetter bool) {
			ast.Inspect(n, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CallExpr:
					if name := connCalleeName(n.Fun); setters[name] {
						for _, a := range n.Args {
							walk(a, true)
						}
						return false
					}
				case *ast.Ident:
					if banned[n.Name] {
						report(n.Pos(), "references "+n.Name)
					}
					if columns[n.Name] && (inSetter || rel != readsAllowedIn) {
						report(n.Pos(), "references "+n.Name)
					}
				case *ast.BasicLit:
					if n.Kind != token.STRING {
						return true
					}
					if s, err := strconv.Unquote(n.Value); err == nil && updatesColumn.MatchString(s) {
						report(n.Pos(), "has SQL that updates one of the columns")
					}
					if s, err := strconv.Unquote(n.Value); err == nil && inSetter && (strings.Contains(s, "access_mode") || strings.Contains(s, "allowed_hosts")) {
						report(n.Pos(), "sets one of the columns")
					}
				}
				return true
			})
		}
		walk(file, false)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func connCalleeName(fun ast.Expr) string {
	switch f := fun.(type) {
	case *ast.SelectorExpr:
		return f.Sel.Name
	case *ast.Ident:
		return f.Name
	}
	return ""
}
