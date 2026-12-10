package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// httpaction.Runner.Client returns a copy of the runner's client that never
// follows a redirect, because net/http would otherwise copy a request's
// headers, a credential's included, onto each hop without calling the
// credential again. A host-pinned connection is held to its list by httpaction's
// redirect hook, which only the runner's own request path installs; a client
// taken from Runner.Client() has none, so it must stay a client that follows
// nothing.
//
// This test is the second line: only code that has been audited may call
// Client at all, and each audited caller already neutralizes redirects itself
// (Gmail copies the client and sets CheckRedirect, the MCP executor takes only
// the Transport and builds a client with its own policy), so a change to Client
// cannot widen what they do. Adding a caller means auditing it and naming it
// here.
func TestRunnerClientIsOnlyUsedWithoutRedirects(t *testing.T) {
	t.Parallel()

	audited := map[string]string{
		"internal/integrations/gmail/executors.go":     "newAPI copies the client and returns http.ErrUseLastResponse for every redirect",
		"internal/integrations/gmail/poller.go":        "newAPI copies the client and returns http.ErrUseLastResponse for every redirect",
		"internal/integrations/mcpaction/mcpaction.go": "takes only the Transport; serverclient builds the client and returns http.ErrUseLastResponse",
	}
	repo := root(t)
	fset := token.NewFileSet()
	seen := map[string]bool{}
	for _, dir := range []string{"internal", "cmd", "pkg", "tools"} {
		err := filepath.WalkDir(filepath.Join(repo, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" || d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, "_gen.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(repo, path)
			rel = filepath.ToSlash(rel)
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) != 0 {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Client" {
					return true
				}
				// Only a Runner's Client: the receiver is <x>.Runner or <x>.runner.
				recv, ok := sel.X.(*ast.SelectorExpr)
				if !ok || (recv.Sel.Name != "Runner" && recv.Sel.Name != "runner") {
					return true
				}
				if _, ok := audited[rel]; !ok {
					t.Errorf("%s:%d calls Runner.Client(), which follows redirects with the credential's headers. Copy it and set CheckRedirect, or take only its Transport, then add the file to this test's audited list.", rel, fset.Position(call.Pos()).Line)
				}
				seen[rel] = true
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for rel := range audited {
		if !seen[rel] {
			t.Errorf("%s is audited here but no longer calls Runner.Client(); remove it from the list", rel)
		}
	}
}
