package regressiontest

import (
	"errors"
	"fmt"
	"go/types"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"

	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/goexec"
	"github.com/reliant-labs/forge/internal/naming"
	"github.com/reliant-labs/forge/pkg/svcerr"
)

// callShape is how the test calls the target.
type callShape int

const (
	shapeMethod callShape = iota // a component's method, called directly
	shapeConnectV1
	shapeConnectV2
)

// target is the recorded call, found in the project. Every name in it is the
// project's.
type target struct {
	kind, procedure string
	// dir is project-relative, with slashes.
	dir          string
	pkg          pkgRef
	recv, method string
	shape        callShape
	// migrations is the project's embedded migrations, "" for none.
	migrations   string
	takesContext bool
	returnsError bool
	results      int
	params       []field
	// setup declares svc, and ctx when the method takes one.
	setup    string
	failed   []FailedDependency
	unfilled []UnfilledDep
	decls    goDecls
}

var errNotInCheckout = errors.New("the handler or component that failed is not in this checkout: " +
	"check out the release that raised the issue, or run the command in the project that serves it")

var errOldLibrary = errors.New("the forge library go.mod requires has no tdd.NoServerFault, which the test calls: " +
	"upgrade the project first (`forge project upgrade`)")

// resolve finds the recorded call in the project at root.
func resolve(root, module string, c call) (*target, error) {
	if c.procedure != "" {
		return resolveRPC(root, module, c)
	}
	return resolveComponent(root, module, c)
}

func resolveRPC(root, module string, c call) (*target, error) {
	desc, err := codegen.LoadDescriptorWithQuiet(root, true)
	if err != nil {
		return nil, fmt.Errorf("read the project's service descriptor: %w", err)
	}
	if desc == nil {
		return nil, errors.New("the project has no service descriptor (gen/forge_descriptor): run `forge generate`")
	}
	t := &target{kind: KindRPC, recv: "Service"}
	service := ""
	for _, s := range codegen.ManagedServices(desc.Services) {
		for _, m := range s.Methods {
			procedure := "/" + s.Package + "." + s.Name + "/" + m.Name
			if procedure != c.procedure {
				continue
			}
			if m.ClientStreaming || m.ServerStreaming {
				return nil, fmt.Errorf("%s is a stream; regression tests cover unary rpcs only", procedure)
			}
			t.procedure, t.method, service = procedure, naming.GoCamelCase(m.Name), naming.ServicePackage(s.GenName())
		}
	}
	if service == "" {
		return nil, errNotInCheckout
	}
	comp, err := codegen.ResolveComponentDir(root, "internal/handlers", service)
	if err != nil {
		return nil, err
	}
	if !comp.FromDisk {
		return nil, errNotInCheckout
	}
	dir, err := filepath.Rel(root, comp.Dir)
	if err != nil {
		return nil, err
	}
	t.dir = filepath.ToSlash(dir)
	pkg, err := t.load(root, t.dir)
	if err != nil {
		return nil, err
	}
	t.pkg = pkgRef{module + "/" + t.dir, pkg.Name()}

	recv := pkg.Scope().Lookup("Service")
	if recv == nil {
		return nil, fmt.Errorf("%s declares no Service", t.dir)
	}
	sig := methodOf(recv.Type(), pkg, t.method)
	if sig == nil || sig.Params().Len() != 2 {
		return nil, fmt.Errorf("%s has no handler %s", t.dir, t.method)
	}
	req := sig.Params().At(1).Type()
	t.shape = shapeConnectV2
	if n := namedPointee(req); n != nil && n.TypeArgs().Len() == 1 {
		t.shape, req = shapeConnectV1, types.NewPointer(n.TypeArgs().At(0))
	}
	t.params = []field{fieldOf("", req)}
	t.setSignature(sig)

	h, err := readHarness(filepath.Join(root, t.dir))
	if err != nil {
		return nil, err
	}
	if st := depsOf(pkg); st != nil {
		for f := range st.Fields() {
			if slices.Contains(h.unfilled, f.Name()) {
				t.unfilled = append(t.unfilled, unfilledDep(f))
			}
		}
	}
	deps := t.dependencies(pkg, c.deps, false)
	with := ""
	if deps != "" {
		with = fmt.Sprintf(", %s.With%sDeps(%s.Deps{\n%s})", t.pkg, h.name, t.pkg, deps)
	}
	t.setup = t.notSetUp() + fmt.Sprintf("svc := %s.NewTest%s(t%s)\nctx := %s.AuthedContext(t)", t.pkg, h.name, with, t.pkg)
	return t, nil
}

// harness is what the generated helpers_gen_test.go offers.
type harness struct {
	// name is <Name> in NewTest<Name> and With<Name>Deps.
	name string
	// unfilled are the required Deps fields it has no value for.
	unfilled []string
}

var (
	harnessFactoryRe  = regexp.MustCompile(`(?m)^func NewTest(\w+)\(t \*testing\.T, opts \.\.\.TestOption\) \*Service `)
	harnessUnfilledRe = regexp.MustCompile(`testkit\.Placeholder\(&deps\.(\w+),`)
)

func readHarness(dir string) (harness, error) {
	src, err := os.ReadFile(filepath.Join(dir, "helpers_gen_test.go"))
	if err != nil {
		return harness{}, fmt.Errorf("read the handler's test harness (run `forge generate`): %w", err)
	}
	m := harnessFactoryRe.FindSubmatch(src)
	if m == nil {
		return harness{}, errors.New("the handler's helpers_gen_test.go has no NewTest factory: run `forge generate`")
	}
	h := harness{name: string(m[1])}
	for _, u := range harnessUnfilledRe.FindAllSubmatch(src, -1) {
		h.unfilled = append(h.unfilled, string(u[1]))
	}
	return h, nil
}

func resolveComponent(root, module string, c call) (*target, error) {
	// "<import path>.<Interface>.<Method>", of this module (locate).
	slash := strings.LastIndex(c.function, "/")
	parts := strings.Split(c.function[slash+1:], ".")
	if len(parts) != 3 {
		return nil, errNotInCheckout
	}
	dir := strings.TrimPrefix(path.Join(c.function[:slash], parts[0]), module+"/")
	if fi, err := os.Stat(filepath.Join(root, filepath.FromSlash(dir))); !filepath.IsLocal(dir) || err != nil || !fi.IsDir() {
		return nil, errNotInCheckout
	}
	t := &target{kind: KindComponent, dir: dir}
	pkg, err := t.load(root, dir)
	if err != nil {
		return nil, err
	}
	iface := pkg.Scope().Lookup(parts[1])
	if iface == nil {
		return nil, errNotInCheckout
	}
	sig := methodOf(iface.Type(), pkg, parts[2])
	if sig == nil {
		return nil, errNotInCheckout
	}
	t.pkg, t.recv, t.method = pkgRef{module + "/" + dir, pkg.Name()}, iface.Name(), parts[2]
	t.setSignature(sig)
	if _, err := os.Stat(filepath.Join(root, "db", "embed_gen.go")); err == nil {
		t.migrations = pkgRef{module + "/db", "db"}.String() + ".MigrationsFS"
	}
	for i := range sig.Params().Len() {
		p := sig.Params().At(i)
		if i == 0 && t.takesContext {
			continue
		}
		name := p.Name()
		if name == "" || name == "_" {
			name = fmt.Sprintf("p%d", i) // as the generated recorder names it
		}
		f := fieldOf(name, p.Type())
		if sig.Variadic() && i == sig.Params().Len()-1 {
			f.wrap = "%s..."
		}
		t.params = append(t.params, f)
	}

	ctor, _ := pkg.Scope().Lookup("New").(*types.Func)
	if ctor == nil || ctor.Signature().Params().Len() != 1 || ctor.Signature().Results().Len() == 0 ||
		!isNamed(ctor.Signature().Params().At(0).Type(), pkg.Path(), "Deps") ||
		methodOf(ctor.Signature().Results().At(0).Type(), pkg, t.method) == nil {
		return nil, fmt.Errorf("%s has no New(Deps) that returns a %s: forge cannot construct it", dir, t.recv)
	}
	deps := t.dependencies(pkg, c.deps, true)
	construct := fmt.Sprintf("%s.New(%s.Deps{\n%s})", t.pkg, t.pkg, deps)
	if ctor.Signature().Results().Len() == 1 {
		t.setup = "svc := " + construct
	} else {
		t.setup = "svc, err := " + construct + "\nif err != nil {\nt.Fatalf(\"not set up yet: construct the component: %v\", err)\n}"
	}
	t.setup = t.notSetUp() + t.setup
	if t.takesContext {
		t.setup += "\nctx := t.Context()"
	}
	return t, nil
}

// notSetUp fails the test while a dependency is missing: the nil one's panic
// would read as the production failure reproduced.
func (t *target) notSetUp() string {
	if len(t.unfilled) == 0 {
		return ""
	}
	return fmt.Sprintf("t.Fatal(%q)\n", "not set up yet: supply "+listOf(t.unfilled)+", then delete this line")
}

func listOf(deps []UnfilledDep) string {
	var names []string
	for _, d := range deps {
		names = append(names, d.String())
	}
	return strings.Join(names, ", ")
}

func unfilledDep(f *types.Var) UnfilledDep {
	return UnfilledDep{Field: f.Name(), Type: plain(typeExpr(f.Type()))}
}

// depsOf is the package's Deps struct, nil when it has none.
func depsOf(pkg *types.Package) *types.Struct {
	obj := pkg.Scope().Lookup("Deps")
	if obj == nil {
		return nil
	}
	st, _ := obj.Type().Underlying().(*types.Struct)
	return st
}

func (t *target) setSignature(sig *types.Signature) {
	t.results = sig.Results().Len()
	t.returnsError = t.results > 0 && isError(sig.Results().At(t.results-1).Type())
	t.takesContext = sig.Params().Len() > 0 && isNamed(sig.Params().At(0).Type(), "context", "Context")
}

const tddPath = "github.com/reliant-labs/forge/pkg/tdd"

// load type-checks the package in dir; its dependencies come from the build
// cache. It refuses a project whose forge library has no NoServerFault: the
// CLI can be newer than the library go.mod pins, and the test would not
// compile.
func (t *target) load(root, dir string) (*types.Package, error) {
	pkgs, err := packages.Load(&packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedImports | packages.NeedDeps | packages.NeedTypes | packages.NeedSyntax,
		Dir:  root, Env: goexec.Env(),
	}, "./"+dir, tddPath)
	if err != nil {
		return nil, fmt.Errorf("type-check %s: %w", dir, err)
	}
	var pkg *types.Package
	current := false
	for _, p := range pkgs {
		switch {
		case p.PkgPath == tddPath:
			current = p.Types != nil && p.Types.Scope().Lookup("NoServerFault") != nil
		case len(p.Errors) > 0:
			return nil, fmt.Errorf("%s does not type-check; fix the build first: %w", dir, p.Errors[0])
		default:
			pkg = p.Types
		}
	}
	if pkg == nil {
		return nil, fmt.Errorf("%s is not a Go package", dir)
	}
	if !current {
		return nil, errOldLibrary
	}
	t.decls = newGoDecls(root, pkgs)
	return pkg, nil
}

// dependencies writes the Deps fields the test sets, and records on t which
// fail as they did in production and which have no test value. A handler's
// harness fills every field but the failing ones; for a component (all) the
// test fills them itself.
func (t *target) dependencies(pkg *types.Package, failed []failedCall, all bool) string {
	deps := depsOf(pkg)
	if deps == nil {
		return ""
	}
	failing := map[string][]FailedDependency{}
	for _, c := range failed {
		if d, ok := failedDependency(deps, pkg, c); ok && !slices.Contains(t.failed, d) {
			t.failed = append(t.failed, d)
			failing[d.Field] = append(failing[d.Field], d)
		}
	}
	optional := map[string]bool{}
	fields, _ := codegen.ParseServiceDeps(filepath.Join(t.decls.root, filepath.FromSlash(t.dir)))
	for _, f := range fields {
		optional[f.Name] = f.Optional
	}
	out := ""
	for i := range deps.NumFields() {
		f := deps.Field(i)
		if !f.Exported() || !all && failing[f.Name()] == nil {
			continue
		}
		expr := testValue(f.Type(), pkg, failing[f.Name()])
		if t.migrations != "" && isNamed(f.Type(), "github.com/reliant-labs/forge/pkg/orm", "Context") {
			expr = testkitPkg + "NewMigratedPostgresDB(t, " + t.migrations + ")"
		}
		switch {
		case expr != "":
			out += f.Name() + ": " + expr + ",\n"
		case all && !optional[f.Name()] && zeroOf(f.Type()) == "nil":
			t.unfilled = append(t.unfilled, unfilledDep(f))
		}
	}
	return out
}

// failedDependency finds the Deps field a failed call went through: the one
// of the interface it was recorded for, else the only one with that method (a
// role interface the component declares for itself).
func failedDependency(deps *types.Struct, pkg *types.Package, c failedCall) (FailedDependency, bool) {
	method := c.function[strings.LastIndex(c.function, ".")+1:]
	class := svcerr.ClassServer.String()
	if c.class == svcerr.ClassUser.String() || c.class == svcerr.ClassCanceled.String() {
		class = c.class
	}
	var byMethod []FailedDependency
	for i := range deps.NumFields() {
		f := deps.Field(i)
		n, ok := types.Unalias(f.Type()).(*types.Named)
		if !ok || !types.IsInterface(n) || methodOf(n, pkg, method) == nil || mockOf(n, pkg) == nil {
			continue
		}
		d := FailedDependency{Field: f.Name(), Method: method, Class: class}
		if n.Obj().Pkg() != nil && n.Obj().Pkg().Path()+"."+n.Obj().Name()+"."+method == c.function {
			return d, true
		}
		byMethod = append(byMethod, d)
	}
	if len(byMethod) == 1 {
		return byMethod[0], true
	}
	return FailedDependency{}, false
}

// testValue is the expression a Deps field of type typ gets, "" for none.
func testValue(typ types.Type, pkg *types.Package, failing []FailedDependency) string {
	if n := namedPointee(typ); n != nil {
		if isNamed(n, "log/slog", "Logger") {
			return testkitPkg + "Logger(t)"
		}
		return defaults(n)
	}
	if sig, ok := typ.Underlying().(*types.Signature); ok && sig.Params().Len() == 0 && sig.Results().Len() == 1 && isNamed(sig.Results().At(0).Type(), "time", "Time") {
		return "«time|time».Now"
	}
	n, ok := types.Unalias(typ).(*types.Named)
	if !ok {
		return ""
	}
	mock := mockOf(n, pkg)
	if mock == nil {
		return ""
	}
	fields := ""
	st, _ := mock.Type().Underlying().(*types.Struct)
	for i := 0; st != nil && i < st.NumFields(); i++ {
		for _, d := range failing {
			sig, ok := st.Field(i).Type().(*types.Signature)
			if ok && st.Field(i).Name() == d.Method+"Func" {
				fields += d.Method + "Func: " + failingFunc(sig, d.Class) + ",\n"
			}
		}
	}
	if fields != "" {
		fields = "\n" + fields
	}
	return "&" + typeExpr(mock.Type()) + "{" + fields + "}"
}

// defaults is the config package's constructor of n's default, "" for none.
func defaults(n *types.Named) string {
	pkg := n.Obj().Pkg()
	if pkg == nil {
		return ""
	}
	for _, name := range []string{"Defaults", "Defaults" + n.Obj().Name()} {
		if fn, ok := pkg.Scope().Lookup(name).(*types.Func); ok && fn.Signature().Params().Len() == 0 &&
			fn.Signature().Results().Len() == 1 && types.Identical(fn.Signature().Results().At(0).Type(), types.NewPointer(n)) {
			return pkgRef{pkg.Path(), pkg.Name()}.String() + "." + name + "()"
		}
	}
	return ""
}

// mockOf is the mock forge generates for the interface n: in the package that
// uses it, or in the one that declares it.
func mockOf(n *types.Named, pkg *types.Package) *types.TypeName {
	iface, ok := n.Underlying().(*types.Interface)
	if !ok || n.Obj().Pkg() == nil {
		return nil
	}
	decl := n.Obj().Pkg()
	name := n.Obj().Name()
	qualified := "Mock" + strings.ToUpper(decl.Name()[:1]) + decl.Name()[1:] + name
	for _, at := range []struct {
		pkg  *types.Package
		name string
	}{{pkg, "Mock" + name}, {pkg, qualified}, {decl, "Mock" + name}} {
		if m, ok := at.pkg.Scope().Lookup(at.name).(*types.TypeName); ok && types.Implements(types.NewPointer(m.Type()), iface) {
			return m
		}
	}
	return nil
}

// failingFunc is a mock's method that fails with an error of class.
func failingFunc(sig *types.Signature, class string) string {
	unnamed := func(t *types.Tuple) *types.Tuple {
		var vars []*types.Var
		for v := range t.Variables() {
			vars = append(vars, types.NewParam(0, nil, "", v.Type()))
		}
		return types.NewTuple(vars...)
	}
	// Not an svcerr error: that carries the stack of this mock, and the
	// failure would be reported as the test's own.
	errExpr := errorsPkg + `New("made-up failure of a dependency")`
	switch class {
	case svcerr.ClassUser.String():
		errExpr = svcerrPkg + `FailedPrecondition("made-up refusal of a dependency")`
	case svcerr.ClassCanceled.String():
		errExpr = contextPkg + "Canceled"
	}
	var results []string
	for v := range sig.Results().Variables() {
		if isError(v.Type()) {
			results = append(results, errExpr)
		} else {
			results = append(results, zeroOf(v.Type()))
		}
	}
	return typeExpr(types.NewSignatureType(nil, nil, nil, unnamed(sig.Params()), unnamed(sig.Results()), sig.Variadic())) +
		" {\nreturn " + strings.Join(results, ", ") + "\n}"
}

func methodOf(t types.Type, pkg *types.Package, name string) *types.Signature {
	if !types.IsInterface(t) {
		if _, ok := t.(*types.Pointer); !ok {
			t = types.NewPointer(t)
		}
	}
	obj, _, _ := types.LookupFieldOrMethod(t, false, pkg, name)
	fn, ok := obj.(*types.Func)
	if !ok || !fn.Exported() {
		return nil
	}
	return fn.Signature()
}

func isError(t types.Type) bool { return types.Identical(t, types.Universe.Lookup("error").Type()) }

func isNamed(t types.Type, pkg, name string) bool {
	n, ok := types.Unalias(t).(*types.Named)
	return ok && n.Obj().Name() == name && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == pkg
}

// namedPointee is T of a *T, nil for any other type.
func namedPointee(t types.Type) *types.Named {
	p, ok := types.Unalias(t).(*types.Pointer)
	if !ok {
		return nil
	}
	n, _ := types.Unalias(p.Elem()).(*types.Named)
	return n
}
