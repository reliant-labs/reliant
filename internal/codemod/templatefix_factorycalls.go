package codemod

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/reliant-labs/forge/internal/codegen"
)

func init() {
	registerTemplateFix(templateFix{
		name: "crud-request-factories", version: "v1.40.0",
		short: "Point lifecycle tests at collision-safe request factories",
		long:  "Update scaffolded CRUD lifecycle factory calls, including per-entity files. Edited calls that cannot be recognized safely are reported for manual migration.",
		candidates: func(dir string) ([]string, error) {
			var files []string
			err := walkOwnedGo(dir, func(rel string) error {
				name := filepath.Base(rel)
				if name == "handlers_crud_test.go" || strings.HasPrefix(name, "handlers_crud_") && strings.HasSuffix(name, "_test.go") {
					files = append(files, rel)
				}
				return nil
			})
			return files, err
		},
		rewriteProject: rewriteCRUDFactoryCalls,
	})
}

func rewriteCRUDFactoryCalls(dir, rel string, src []byte) ([]byte, string, string) {
	const manual = "check edited lifecycle factory calls: use the collision-safe request factory emitted by forge generate"
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, rel, src, 0)
	if err != nil {
		return nil, "", manual
	}
	module, err := codegen.GetModulePath(dir)
	if err != nil {
		return nil, "", manual
	}
	services, err := codegen.ParseServicesFromProtos("", dir)
	if err != nil {
		return nil, "", manual
	}
	factories := map[string]bool{}
	for _, svc := range services {
		for _, method := range svc.Methods {
			if strings.HasPrefix(method.Name, "Create") {
				input := codegen.MethodTemplateData{InputType: method.InputType}
				factories["New"+input.InputGoName()] = true
			}
		}
	}
	pkg := strings.TrimSuffix(f.Name.Name, "_test")
	handlerDir := filepath.Dir(filepath.Join(dir, rel))
	importPath := module + "/" + filepath.ToSlash(filepath.Dir(rel))
	aliases := map[string]bool{}
	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		if p != importPath {
			continue
		}
		alias := pkg
		if imp.Name != nil {
			alias = imp.Name.Name
		}
		if alias == "." {
			return nil, "", manual
		}
		aliases[alias] = true
	}
	type edit struct {
		start, end int
		name       string
	}
	var edits []edit
	next := ""
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || !strings.HasPrefix(fn.Name.Name, "TestCRUD_") || !strings.HasSuffix(fn.Name.Name, "_Lifecycle") {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			qualifier, ok := sel.X.(*ast.Ident)
			if !ok || !aliases[qualifier.Name] || qualifier.Obj != nil {
				return true
			}
			base := sel.Sel.Name
			// Only create-input factories from the service inventory qualify.
			// Setup helpers also start with New and have package declarations,
			// but must not be mistaken for colliding request factories.
			if !factories[base] {
				return true
			}
			name := codegen.RequestFactoryName(handlerDir, pkg, base)
			if name == base {
				return true
			}
			// Only the template's direct factory calls are rewritten. A function
			// value, wrapper, or edited argument list needs the author's review.
			safe := false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || call.Fun != sel || len(call.Args) < 3 || len(call.Args) > 4 || call.Ellipsis.IsValid() {
					return true
				}
				t, tok := call.Args[0].(*ast.Ident)
				db, dbok := call.Args[1].(*ast.Ident)
				index, iok := call.Args[2].(*ast.BasicLit)
				safe = tok && dbok && iok && t.Name == "t" && db.Name == "db" && index.Kind == token.INT
				if len(call.Args) == 4 {
					owner, ok := call.Args[3].(*ast.CallExpr)
					if !ok {
						safe = false
						return true
					}
					s, ok := owner.Fun.(*ast.SelectorExpr)
					if !ok {
						safe = false
						return true
					}
					q, ok := s.X.(*ast.Ident)
					safe = safe && ok && q.Name == qualifier.Name && s.Sel.Name == "FactoryOwner"
				}
				return true
			})
			if !safe {
				next = manual
				return true
			}
			edits = append(edits, edit{fs.Position(sel.Sel.Pos()).Offset, fs.Position(sel.Sel.End()).Offset, name})
			return true
		})
	}
	if len(edits) == 0 {
		return nil, "", next
	}
	out := append([]byte(nil), src...)
	for i := len(edits) - 1; i >= 0; i-- {
		e := edits[i]
		out = append(out[:e.start], append([]byte(e.name), out[e.end:]...)...)
	}
	return out, "use collision-safe CRUD request factories", next
}
