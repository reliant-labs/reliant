// File: internal/codegen/harness_packages.go
//
// The doubles of an INTERNAL PACKAGE's test harness (NewTest<Pkg>). They are
// decided by the rules a handler's are (computeDepsDoubles, harness_mocks.go):
// forge's mock where a mock_gen.go has one, else a synthesized Stub<Field>. A
// package's harness used to fill Logger, Config and DB alone, so NewTest<Pkg>
// died in New for every package with a required collaborator.
//
// Three things differ from a handler's harness:
//
//   - With<Pkg>Deps replaces the defaults whole, as it always has: a test
//     that passes an incomplete Deps to see New refuse it still does.
//   - Only a REQUIRED field gets a double. A stub type for each optional one
//     would be generated into packages whose tests have never had it.
//   - A field the harness cannot fill is reported by what its type is, not by
//     how it is spelled. Packages take far more plain values than handlers (a
//     time.Duration, a struct of settings), and none of those is a
//     collaborator to supply.

package codegen

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"
)

// setPackageDoubles decides how the harness of the internal package in dir
// fills each required Deps field. importPath is the package's path below
// internal/.
func (d *componentTestHelperData) setPackageDoubles(dir, importPath string, resolver *typesResolver) {
	if resolver == nil {
		resolver = newTypesResolver(dir, nil)
	}
	decls := readPackageDecls(dir)
	filled := map[string]bool{"Logger": d.HasLogger, "Config": d.ConfigImport != "", "DB": d.HasDB}

	stubs, mocks, unresolved := computeDepsDoublesIn(dir, resolver, harnessScope{filled: filled, declared: decls.names})
	svc := BootstrapTestServiceData{Alias: d.Package, ImportPath: importPath}
	for _, s := range stubs {
		if s.Optional {
			continue
		}
		// The harness is in the package, so its own interface is bare.
		s.InterfaceQualified = strings.TrimPrefix(s.InterfaceQualified, "<alias>.")
		if p := unimportable(s.ExtraImports, d.Module+"/internal/"+importPath); p != "" {
			d.UnresolvedStubs = append(d.UnresolvedStubs, UnresolvedAutoStub{FieldName: s.FieldName, TypeExpr: s.InterfaceQualified,
				Reason: "Its methods name types of\n\t\t// " + p + ", which this package may not import"})
			continue
		}
		svc.AutoStubs = append(svc.AutoStubs, s)
	}
	for _, m := range mocks {
		if !m.Optional {
			svc.AutoMocks = append(svc.AutoMocks, m)
		}
	}
	svcs := []BootstrapTestServiceData{svc}
	reconcileDoubleAliases(svcs, d.packageHarnessNames(decls.names))
	d.AutoStubs, d.AutoMocks = svcs[0].AutoStubs, svcs[0].AutoMocks
	d.ExtraImports = mergeExtraImports(svcs)

	// computeFuncDefaults' second result, the funcs with no default, is
	// among the unfilled fields.
	d.FuncDefaults, _ = computeFuncDefaults(dir)
	d.markFuncDefaultImports()

	d.UnfilledDeps = computeUnfilledDepsIn(dir, filled)
	imports, _ := collectImports(dir)
	for _, u := range unresolved {
		switch resolver.selectorKind(u.TypeExpr, imports) {
		case depsPlainValue:
		case depsNilable:
			d.UnfilledDeps = append(d.UnfilledDeps, u)
		default:
			d.UnresolvedStubs = append(d.UnresolvedStubs, u)
		}
	}
	d.addLocallyNamedDeps(dir, filled, decls, imports, resolver)
}

// unimportable is the first of imports the package at from may not import: an
// internal/ package of a tree from is not in. "" when it may import them all.
func unimportable(imports []ExtraImport, from string) string {
	for _, imp := range imports {
		segs := strings.Split(imp.Path, "/")
		for i := len(segs) - 1; i >= 0; i-- {
			if segs[i] != "internal" {
				continue
			}
			tree := strings.Join(segs[:i], "/")
			if tree == "" || from != tree && !strings.HasPrefix(from, tree+"/") {
				return imp.Path
			}
			break
		}
	}
	return ""
}

// addLocallyNamedDeps reports the required fields whose type is a name this
// package gives to something the harness cannot build: `type Members func(…)`,
// or `type Rows = store.Rows` for an interface of another package.
func (d *componentTestHelperData) addLocallyNamedDeps(dir string, filled map[string]bool, decls packageDecls, imports map[string]string, resolver *typesResolver) {
	mocked := map[string]bool{}
	for _, m := range d.AutoMocks {
		mocked[m.FieldName] = true
	}
	fields, _ := ParseServiceDeps(dir)
	for _, f := range fields {
		t := strings.TrimSpace(f.Type)
		under, ok := decls.types[t]
		if !ok || f.Optional || filled[f.Name] || mocked[f.Name] {
			continue
		}
		switch u := under.(type) {
		case *ast.FuncType, *ast.MapType, *ast.ChanType, *ast.StarExpr:
			d.UnfilledDeps = append(d.UnfilledDeps, UnresolvedAutoStub{FieldName: f.Name, TypeExpr: t})
		case *ast.ArrayType:
			if u.Len == nil {
				d.UnfilledDeps = append(d.UnfilledDeps, UnresolvedAutoStub{FieldName: f.Name, TypeExpr: t})
			}
		case *ast.SelectorExpr:
			q, ok := u.X.(*ast.Ident)
			if !ok {
				continue
			}
			target := q.Name + "." + u.Sel.Name
			switch resolver.selectorKind(target, imports) {
			case depsNilable:
				d.UnfilledDeps = append(d.UnfilledDeps, UnresolvedAutoStub{FieldName: f.Name, TypeExpr: t})
			case depsInterface:
				d.UnresolvedStubs = append(d.UnresolvedStubs, UnresolvedAutoStub{FieldName: f.Name, TypeExpr: t,
					Reason: "It names " + target + ", and forge builds a double only for an\n\t\t// interface the field names directly"})
			}
		}
	}
}

// packageHarnessNames is every name the package's harness file cannot use as
// an import alias for another path: what the package declares, the locals of
// NewTest<Pkg>, and the imports the template writes itself.
func (d *componentTestHelperData) packageHarnessNames(declared map[string]bool) map[string]string {
	used := map[string]string{
		"slog":        "log/slog",
		"testing":     "testing",
		"time":        "time",
		"ulid":        "github.com/oklog/ulid/v2",
		"contractkit": "github.com/reliant-labs/forge/pkg/contractkit",
		"orm":         "github.com/reliant-labs/forge/pkg/orm",
		"testkit":     "github.com/reliant-labs/forge/pkg/testkit",
		"forgedb":     d.Module + "/db",
	}
	if d.ConfigImport != "" {
		used["config"] = d.ConfigImport
	}
	for _, local := range []string{"t", "opts", "cfg", "deps", "svc", "err", "unfilled"} {
		used[local] = ""
	}
	for name := range declared {
		used[name] = ""
	}
	return used
}

// markFuncDefaultImports sets the imports the func defaults' expressions need.
func (d *componentTestHelperData) markFuncDefaultImports() {
	for _, fd := range d.FuncDefaults {
		d.NeedsTime = d.NeedsTime || fd.NeedsTime
		d.NeedsULID = d.NeedsULID || fd.NeedsULID
	}
}

// packageDecls is what a package's files declare at package level.
type packageDecls struct {
	names map[string]bool
	// types is each declared type's right-hand side.
	types map[string]ast.Expr
}

// readPackageDecls reads the package-level declarations a harness file in dir
// shares a scope with: those of the package's own files, its in-package tests
// included. The harness file itself, and an external <pkg>_test file, are not
// among them.
func readPackageDecls(dir string) packageDecls {
	out := packageDecls{names: map[string]bool{}, types: map[string]ast.Expr{}}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || n == componentTestHelperFile {
			continue
		}
		f, perr := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, n), nil, parser.SkipObjectResolution)
		if perr != nil || strings.HasSuffix(n, "_test.go") && strings.HasSuffix(f.Name.Name, "_test") {
			continue
		}
		for _, decl := range f.Decls {
			switch decl := decl.(type) {
			case *ast.FuncDecl:
				if decl.Recv == nil {
					out.names[decl.Name.Name] = true
				}
			case *ast.GenDecl:
				for _, spec := range decl.Specs {
					switch spec := spec.(type) {
					case *ast.TypeSpec:
						out.names[spec.Name.Name] = true
						out.types[spec.Name.Name] = spec.Type
					case *ast.ValueSpec:
						for _, id := range spec.Names {
							out.names[id.Name] = true
						}
					}
				}
			}
		}
	}
	return out
}

// depsTypeKind is what a Deps field's `<pkg>.<Type>` is.
type depsTypeKind int

const (
	depsUnknown    depsTypeKind = iota // its package did not load
	depsInterface                      // an interface
	depsNilable                        // a named func, map, slice, pointer or channel type
	depsPlainValue                     // a struct, a number, a string
)

// selectorKind reads what selector `<pkg>.<Type>` names, through imports.
func (r *typesResolver) selectorKind(selector string, imports map[string]string) depsTypeKind {
	alias, name, ok := strings.Cut(selector, ".")
	if !ok || imports[alias] == "" {
		return depsUnknown
	}
	pkg := r.pkg(imports[alias])
	if pkg == nil {
		return depsUnknown
	}
	tn, ok := pkg.Scope().Lookup(name).(*types.TypeName)
	if !ok {
		return depsUnknown
	}
	switch tn.Type().Underlying().(type) {
	case *types.Interface:
		return depsInterface
	case *types.Signature, *types.Map, *types.Slice, *types.Pointer, *types.Chan:
		return depsNilable
	}
	return depsPlainValue
}
