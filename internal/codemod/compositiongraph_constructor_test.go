package codemod

import (
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"testing"

	"github.com/reliant-labs/forge/internal/codegen"
)

// Whatever generate writes for a node, the codemod takes for the construction
// NewComponents describes: it never refuses a method nobody edited.
func TestReturnsOtherwise_AcceptsEveryBodyGenerateWrites(t *testing.T) {
	// A new field is a new form: add it to cgNode.constructor and to the loop.
	if n := reflect.TypeFor[codegen.GraphConstructor]().NumField(); n != 7 {
		t.Errorf("codegen.GraphConstructor has %d fields, and this test knows 7", n)
	}
	seen := map[string]bool{}
	for i := range 8 {
		n := &cgNode{field: "Tasks", typ: "tasks.Service", alias: "tasks", ctor: "New", fallible: i&1 != 0, optional: i&2 != 0}
		if i&4 != 0 {
			n.wrap = "tasks.NewServiceWithForgeMiddleware"
		}
		src := "package app\n" + n.constructor("tasks.Deps{\n\t\tLogger: g.Log,\n\t}").Method()
		f := &cgFile{rel: "graph_compose.go", src: []byte(src), fset: token.NewFileSet()}
		var err error
		if f.ast, err = parser.ParseFile(f.fset, f.rel, src, parser.ParseComments); err != nil {
			t.Fatalf("%s\n%v", src, err)
		}
		if why := differs(&cgNode{field: n.field, typ: n.typ, alias: n.alias, ctor: n.ctor, wrap: n.wrap, fallible: n.fallible, optional: n.optional, keys: []string{"Logger"}, values: map[string]string{"Logger": "g.Log"}}, f, f.ast.Decls[0].(*ast.FuncDecl)); why != "" {
			t.Errorf("fallible %v, optional %v, wrap %q is refused (%s):%s", n.fallible, n.optional, n.wrap, why, src)
		}
		seen[n.constructor("").Body()] = true
	}
	if len(seen) != 6 {
		t.Errorf("generate writes %d bodies, want 6", len(seen))
	}
}
