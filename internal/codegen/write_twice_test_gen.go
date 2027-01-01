package codegen

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/forge/internal/naming"
	"github.com/reliant-labs/forge/internal/templates"
)

const writeTwiceTestPrefix = "handlers_write_twice_"

// WriteTwiceTestFileName is the born write-twice test of one rpc, named from
// the rpc alone like ScaffoldTestFileName.
func WriteTwiceTestFileName(rpc string) string {
	return writeTwiceTestPrefix + buildSafeStem(naming.ToSnakeCase(rpc)) + "_test.go"
}

// IsWriteTwiceTestFile reports whether a bare filename is a born write-twice
// test.
func IsWriteTwiceTestFile(name string) bool {
	return strings.HasPrefix(name, writeTwiceTestPrefix) && strings.HasSuffix(name, "_test.go")
}

// wantsWriteTwiceTest reports whether m is a unary write its author declared
// safe to repeat. `idempotency_key` does not count: scaffold writes it on
// every Create, and nothing enforces a key.
func wantsWriteTwiceTest(m Method) bool {
	return m.Idempotent && !m.NoSideEffects && !m.ClientStreaming && !m.ServerStreaming && ReadVerb(m.Name) == ""
}

// writeWriteTwiceTests scaffolds a tdd.WriteTwice test, once, for each rpc of
// svc that wants one and is still forge's untouched stub.
//
// The stub condition is what keeps an upgrade green: the test skips while the
// rpc is a stub and fails from the first implementation until its request is
// filled in, so one born beside a finished handler would turn a suite red
// that nobody had touched. A package whose harness has no migrated test
// database has nothing to compare and gets none.
func writeWriteTwiceTests(svc ServiceDef, projectDir, handlerDir string, harness BootstrapTestServiceData, hasMigrations bool) error {
	if !hasMigrations || (!harness.HasDB && len(harness.StoreDefaults) == 0) {
		return nil
	}
	wanted := map[string]bool{}
	for _, m := range svc.Methods {
		if wantsWriteTwiceTest(m) {
			wanted[m.GoName()] = true
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	stubs := pristineStubs(handlerDir, wanted)
	declared := declaredTestFuncs(handlerDir)

	data := mapServiceDefToTemplateData(svc, projectDir)
	data.ServicePackage = harness.Package
	data.ServiceImportPath = filepath.Base(handlerDir)
	data.TestHelperName = harness.FieldName
	data.UnfilledDeps = UnfilledDepsFor(handlerDir)
	for _, m := range data.Methods {
		name := WriteTwiceTestFileName(m.Name)
		if !stubs[m.GoName()] || declared["Test"+m.GoName()+"_WriteTwice"] != "" {
			continue
		}
		one := data
		one.Methods = []MethodTemplateData{m}
		content, err := templates.ServiceTemplates().Render("write_twice_test.go.tmpl", one)
		if err != nil {
			return fmt.Errorf("render write_twice_test.go.tmpl for %s: %w", m.Name, err)
		}
		if _, err := writeUserScaffoldIfAbsent(filepath.Join(handlerDir, name), content); err != nil {
			return fmt.Errorf("write %s: %w", name, err)
		}
	}
	return nil
}

// RequestImports is the import of the request message alone, for a test that
// discards the response.
func (d ServiceTemplateData) RequestImports() []GoImport {
	var imps []GoImport
	for _, m := range d.Methods {
		imps = append(imps, m.InputImport)
	}
	return d.messageImports(imps)
}

// pristineStubs returns the wanted *Service methods in dir that are still
// forge's untouched stub (isPristineUnwiredStub). A file that does not parse
// is skipped, so its rpcs get no test this run.
func pristineStubs(dir string, wanted map[string]bool) map[string]bool {
	out := map[string]bool{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		for _, decl := range f.Decls {
			if fd, ok := decl.(*ast.FuncDecl); ok && isPristineUnwiredStub(fd, wanted) {
				out[fd.Name.Name] = true
			}
		}
	}
	return out
}
