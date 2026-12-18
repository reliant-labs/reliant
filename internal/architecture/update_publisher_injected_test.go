package architecture

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// ─── production passes the update publisher; it never reads the repo's ─────
//
// A service that commits a chat or user update publishes it to the web
// clients watching it through a core.UpdatePublisher: the app's update hubs
// (app.NewUpdatePublisher). The repository facade also carries one
// (db.Repo.SetUpdatePublisher / UpdatePublisher), and the constructors that
// build a service from a bare *db.Repo (rowreads.WithRepo, chatupdates.Over,
// questions.NewFromRepo, ...) publish through it. Production used to set the
// repository's publisher to the hubs and build through those constructors.
// Now every server role is handed the hubs explicitly (the Publishing forms
// and NewFromORM), and the repository's publisher is the tests' sugar until
// the test harness stops handing out a *db.Repo (plan R7).
//
// Nothing sets the repository's publisher in production any more, so a
// production path that went back to it would build, pass every test that
// sets it, and publish NOTHING: the clients would show a stale chat until
// their next snapshot. This guard fails that path in the server roles'
// non-test code (serverClosure):
//
//   - a use of X.UpdatePublisher or X.SetUpdatePublisher, other than the
//     graph's own UpdatePublisher node (g.UpdatePublisher() and its memo in
//     a *Graph method of internal/app);
//   - any use of a repoPublisherForms constructor,
//
// each outside the bodies of those constructors themselves; and
//
//   - a publisherOptions literal that hands over the repository without the
//     publisher beside it: its zero Publisher publishes nothing.

// repoPublisherForms are the constructors that publish through the
// repository's update publisher, by module-relative package: the tests'
// forms, each beside the production form that takes the publisher. A
// function added here is test sugar; production may not use it.
var repoPublisherForms = map[string][]string{
	"internal/db":                     {"ChatActivity", "Repo.UpdatePublisher", "Repo.SetUpdatePublisher"},
	"internal/chatupdates":            {"Over"},
	"internal/messagewrite":           {"Over"},
	"internal/questions":              {"NewFromRepo"},
	"internal/approvalclose":          {"NewFromRepo"},
	"internal/rowreads":               {"WithRepo", "DraftsOf", "WorkflowsOf", "ChatWritesOf", "StatusesOf", "MessageWritesOf", "UpdatesOf", "repoPublisher"},
	"internal/pipeline/pipelinestore": {"WithRepo"},
	"internal/workflow/catalogpin":    {"WithRepo"},
	"internal/triggers":               {"NewStores"},
	"internal/llm/tools":              {"WithChats"},
}

// publisherOptions are the option structs that hand a repository to code
// that writes through it, by module-relative package and type: the field
// holding the repository, and the Publisher field that must be set with it.
var publisherOptions = map[string]map[string]string{
	"internal/llm/tools":   {"ToolsOptions": "Repo"},
	"internal/workersetup": {"Config": "Database"},
}

// repoPublisherMethods are the repository's publisher methods.
var repoPublisherMethods = map[string]bool{"UpdatePublisher": true, "SetUpdatePublisher": true}

func TestProductionPassesTheUpdatePublisher(t *testing.T) {
	t.Parallel()
	repo := root(t)
	closure, err := serverClosure(repo)
	if err != nil {
		t.Fatalf("server import closure: %v", err)
	}
	for pkg := range repoPublisherForms {
		if !closure[pkg] {
			t.Errorf("%s is not in the server roles' import closure: drop it from repoPublisherForms, or fix the path", pkg)
		}
	}
	var violations []string
	for _, pkg := range sortedSet(closure) {
		found, err := repoPublisherUses(pkg, filepath.Join(repo, pkg))
		if err != nil {
			t.Fatalf("%s: %v", pkg, err)
		}
		violations = append(violations, found...)
	}
	if len(violations) > 0 {
		t.Errorf("production reads the repository's update publisher, which nothing sets outside the tests, so these "+
			"updates would reach no client. Pass the publisher instead: the app's g.UpdatePublisher() or a Deps "+
			"field `Publisher core.UpdatePublisher`, into the Publishing / NewFromORM form beside each constructor:\n  %s",
			strings.Join(violations, "\n  "))
	}
}

// repoPublisherUses judges one package's non-test files: each use of the
// repository's publisher outside the repoPublisherForms bodies, as
// file:line: what.
func repoPublisherUses(pkg, dir string) ([]string, error) {
	files, err := packageFiles(dir)
	if err != nil {
		return nil, err
	}
	forms := map[string]map[string]bool{}
	for p, names := range repoPublisherForms {
		forms[p] = map[string]bool{}
		for _, n := range names {
			forms[p][n] = true
		}
	}
	own := forms[pkg]
	fset := token.NewFileSet()
	var out []string
	for _, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		f, err := parser.ParseFile(fset, path, src, parser.ParseComments)
		if err != nil {
			return nil, err
		}
		if ignored(f) {
			continue
		}
		// imports: local name → module-relative package, for the packages
		// that declare a form.
		imports := map[string]string{}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			rel, ok := strings.CutPrefix(p, reliantModule+"/")
			if !ok || (forms[rel] == nil && publisherOptions[rel] == nil) {
				continue
			}
			name := filepath.Base(rel)
			if imp.Name != nil {
				name = imp.Name.Name
			}
			imports[name] = rel
		}
		report := func(n ast.Node, what string) {
			pos := fset.Position(n.Pos())
			out = append(out, fmt.Sprintf("%s/%s:%d: %s", pkg, filepath.Base(pos.Filename), pos.Line, what))
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			sel, ok := lit.Type.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkgID, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			repoField := publisherOptions[imports[pkgID.Name]][sel.Sel.Name]
			if repoField == "" {
				return true
			}
			keys := map[string]bool{}
			for _, el := range lit.Elts {
				if kv, ok := el.(*ast.KeyValueExpr); ok {
					if k, ok := kv.Key.(*ast.Ident); ok {
						keys[k.Name] = true
					}
				}
			}
			if keys[repoField] && !keys["Publisher"] {
				report(lit, fmt.Sprintf("%s.%s{%s: ...} without Publisher publishes nothing", pkgID.Name, sel.Sel.Name, repoField))
			}
			return true
		})
		for _, decl := range f.Decls {
			name, graphRecv := declName(decl, pkg)
			if name != "" && own[name] {
				continue // a form's own body is the tests' sugar
			}
			var scan func(ast.Node) bool
			scan = func(n ast.Node) bool { return inspectUse(n, imports, forms, own, graphRecv, report, scan) }
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Body != nil {
					ast.Inspect(d.Body, scan)
				}
			case *ast.GenDecl:
				// Only the values a var or const is initialized with: a
				// type's field and method names are not uses.
				for _, spec := range d.Specs {
					if vs, ok := spec.(*ast.ValueSpec); ok {
						for _, v := range vs.Values {
							ast.Inspect(v, scan)
						}
					}
				}
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// inspectUse reports n if it uses the repository's publisher, and says
// whether to look inside it; scan judges the parts it walks itself.
func inspectUse(n ast.Node, imports map[string]string, forms map[string]map[string]bool, own map[string]bool, graphRecv string, report func(ast.Node, string), scan func(ast.Node) bool) bool {
	switch x := n.(type) {
	case *ast.KeyValueExpr:
		// A composite literal's key names a field, not a form.
		if _, ok := x.Key.(*ast.Ident); ok {
			ast.Inspect(x.Value, scan)
			return false
		}
	case *ast.SelectorExpr:
		if id, ok := x.X.(*ast.Ident); ok {
			if rel, ok := imports[id.Name]; ok {
				if forms[rel][x.Sel.Name] {
					report(x, fmt.Sprintf("%s.%s publishes through the repository's update publisher", id.Name, x.Sel.Name))
				}
				return false
			}
		}
		if graphRecv != "" && rootIdent(x.X) == graphRecv && x.Sel.Name == "UpdatePublisher" {
			return false // the graph's UpdatePublisher node (g.UpdatePublisher(), its memo g.m.UpdatePublisher): the hubs
		}
		if repoPublisherMethods[x.Sel.Name] {
			report(x, fmt.Sprintf("%s reads or sets the repository's update publisher", x.Sel.Name))
		}
		ast.Inspect(x.X, scan)
		return false
	case *ast.Ident:
		if own[x.Name] {
			report(x, fmt.Sprintf("%s publishes through the repository's update publisher", x.Name))
		}
	}
	return true
}

// rootIdent is the identifier a selector chain starts from (g in g.m.X).
func rootIdent(e ast.Expr) string {
	for {
		switch x := e.(type) {
		case *ast.Ident:
			return x.Name
		case *ast.SelectorExpr:
			e = x.X
		default:
			return ""
		}
	}
}

// declName is a top-level function's name in repoPublisherForms' terms
// (Func, or Recv.Method), and its receiver's name when it is a *Graph method
// of internal/app.
func declName(decl ast.Decl, pkg string) (name, graphRecv string) {
	fd, ok := decl.(*ast.FuncDecl)
	if !ok {
		return "", ""
	}
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return fd.Name.Name, ""
	}
	typ := fd.Recv.List[0].Type
	if star, ok := typ.(*ast.StarExpr); ok {
		typ = star.X
	}
	recv, _ := typ.(*ast.Ident)
	if recv == nil {
		return "", ""
	}
	if pkg == "internal/app" && recv.Name == "Graph" && len(fd.Recv.List[0].Names) == 1 {
		graphRecv = fd.Recv.List[0].Names[0].Name
	}
	return recv.Name + "." + fd.Name.Name, graphRecv
}

func sortedSet(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// TestProductionPassesTheUpdatePublisherCatchesEachUse proves the detector on
// a package written for it: a guard that finds nothing proves nothing.
func TestProductionPassesTheUpdatePublisherCatchesEachUse(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := `package app

import (
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	rr "github.com/reliant-labs/reliant/internal/rowreads"
)

type Graph struct{}

func (g *Graph) UpdatePublisher() any { return nil }

func (g *Graph) good() {
	_ = g.UpdatePublisher()
	_ = rr.Publishing(nil, g.UpdatePublisher())
}

func bad(repo, g any) {
	_ = rr.WithRepo(repo)
	_ = chatupdates.Over(repo)
	_ = Deps{Pub: repo.UpdatePublisher()}
	repo.SetUpdatePublisher(nil)
	_ = g.UpdatePublisher()
	f := rr.DraftsOf
	_ = f
	_ = &tools.ToolsOptions{Repo: repo}
	_ = &tools.ToolsOptions{Repo: repo, Publisher: nil}
}
`
	if err := os.WriteFile(filepath.Join(dir, "bad.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	found, err := repoPublisherUses("internal/app", dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"internal/app/bad.go:19: rr.WithRepo publishes through the repository's update publisher",
		"internal/app/bad.go:20: chatupdates.Over publishes through the repository's update publisher",
		"internal/app/bad.go:21: UpdatePublisher reads or sets the repository's update publisher",
		"internal/app/bad.go:22: SetUpdatePublisher reads or sets the repository's update publisher",
		"internal/app/bad.go:23: UpdatePublisher reads or sets the repository's update publisher",
		"internal/app/bad.go:24: rr.DraftsOf publishes through the repository's update publisher",
		"internal/app/bad.go:26: tools.ToolsOptions{Repo: ...} without Publisher publishes nothing",
	}
	if strings.Join(found, "\n") != strings.Join(want, "\n") {
		t.Errorf("findings:\n  %s\nwant:\n  %s", strings.Join(found, "\n  "), strings.Join(want, "\n  "))
	}

	// Inside a package that declares forms, an unqualified use outside a
	// form's body is one too; the forms' own bodies are the tests' sugar.
	dir = t.TempDir()
	src = `package rowreads

func WithRepo(repo any) any { return Publishing(repo, repoPublisher(repo)) }

func repoPublisher(repo any) any { return repo.UpdatePublisher() }

func Publishing(repo, pub any) any { return nil }

func leaky(repo any) any { return Publishing(repo, repoPublisher(repo)) }
`
	if err := os.WriteFile(filepath.Join(dir, "rowreads.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	found, err = repoPublisherUses("internal/rowreads", dir)
	if err != nil {
		t.Fatal(err)
	}
	want = []string{"internal/rowreads/rowreads.go:9: repoPublisher publishes through the repository's update publisher"}
	if strings.Join(found, "\n") != strings.Join(want, "\n") {
		t.Errorf("findings:\n  %s\nwant:\n  %s", strings.Join(found, "\n  "), strings.Join(want, "\n  "))
	}
}
