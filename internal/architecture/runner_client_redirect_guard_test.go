package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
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
		"internal/integrations/gmail/attachment.go":    "newAPI copies the client and returns http.ErrUseLastResponse for every redirect",
		"internal/integrations/gmail/executors.go":     "newAPI copies the client and returns http.ErrUseLastResponse for every redirect",
		"internal/integrations/gmail/list.go":          "newAPI copies the client and returns http.ErrUseLastResponse for every redirect",
		"internal/integrations/gmail/poller.go":        "newAPI copies the client and returns http.ErrUseLastResponse for every redirect",
		"internal/integrations/mcpaction/mcpaction.go": "takes only the Transport; serverclient builds the client and returns http.ErrUseLastResponse",
		"internal/integrations/reliantcloud/poller.go": "client takes only the Transport and builds a client that returns http.ErrUseLastResponse",
		"internal/integrations/reliantcloud/reads.go":  "target copies the client and returns http.ErrUseLastResponse for every redirect",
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

// httpaction.Runner.WithRootCAs and WithTransport replace what a runner trusts
// and where its requests go. They exist for tests that talk to a local server;
// production code takes the guarded runner as it is built, with the system
// roots and the SSRF guard's dialer. So only test code may call them: a
// _test.go file, or the one test-support package below, which no non-test code
// may import.
//
// A call is a selector named WithRootCAs or WithTransport on anything that is
// not an imported package name (llm.WithTransport is another package's option).
func TestOnlyTestsMayReplaceARunnersTransportOrRoots(t *testing.T) {
	t.Parallel()

	const testSupportFile = "internal/integrations/inputoptions/inputoptionstest/github.go"
	const testSupportPkg = "github.com/reliant-labs/reliant/internal/integrations/inputoptions/inputoptionstest"

	repo := root(t)
	fset := token.NewFileSet()
	var importsTestSupport []string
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
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(repo, path)
			rel = filepath.ToSlash(rel)
			for _, imp := range file.Imports {
				if p, _ := strconv.Unquote(imp.Path.Value); p == testSupportPkg {
					importsTestSupport = append(importsTestSupport, rel)
				}
			}
			if rel == testSupportFile {
				return nil
			}
			for _, f := range runnerReplacers(fset, file) {
				t.Errorf("%s calls %s, which replaces a runner's transport or roots. Only _test.go files (and %s) may.", rel, f, testSupportFile)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range importsTestSupport {
		if !strings.HasPrefix(rel, "internal/integrations/inputoptions/inputoptionstest/") {
			t.Errorf("%s imports the test-support package %s, which may call WithRootCAs: only tests may import it", rel, testSupportPkg)
		}
	}
}

// runnerReplacers lists the WithRootCAs and WithTransport calls of file on
// anything that is not an imported package.
func runnerReplacers(fset *token.FileSet, file *ast.File) []string {
	pkgs := map[string]bool{}
	for _, imp := range file.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		name := p[strings.LastIndex(p, "/")+1:]
		if imp.Name != nil {
			name = imp.Name.Name
		}
		pkgs[name] = true
	}
	var out []string
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok || (sel.Sel.Name != "WithRootCAs" && sel.Sel.Name != "WithTransport") {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); ok && pkgs[id.Name] {
			return true
		}
		out = append(out, sel.Sel.Name+" at line "+strconv.Itoa(fset.Position(sel.Pos()).Line))
		return true
	})
	return out
}

// The checker flags each way to call them and leaves another package's option
// alone.
func TestRunnerReplacerCheckerFlagsEveryCallShape(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		src  string
		want int
	}{
		"direct call":         {"package p\nfunc f(r R) { r.WithTransport(nil) }", 1},
		"chained":             {"package p\nfunc f() { _ = New(g).WithRootCAs(pool) }", 1},
		"method value":        {"package p\nfunc f(r R) { fn := r.WithRootCAs; _ = fn }", 1},
		"both":                {"package p\nfunc f(r R) { r.WithRootCAs(nil).WithTransport(nil) }", 2},
		"field of a struct":   {"package p\nfunc f(s S) { s.runner.WithTransport(nil) }", 1},
		"another package's":   {"package p\nimport \"x/llm\"\nfunc f() { _ = llm.WithTransport(nil) }", 0},
		"aliased package's":   {"package p\nimport l \"x/llm\"\nfunc f() { _ = l.WithTransport(nil) }", 0},
		"the definition only": {"package p\nfunc (r *R) WithTransport(rt T) *R { return r }", 0},
	} {
		file, err := parser.ParseFile(token.NewFileSet(), "x.go", tc.src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := runnerReplacers(token.NewFileSet(), file); len(got) != tc.want {
			t.Errorf("%s: want %d finding(s), got %v", name, tc.want, got)
		}
	}
}
