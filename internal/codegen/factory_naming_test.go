package codegen

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A package that declares NewCreateWidgetRequest by hand (control-plane's
// deploy handler declares a NewDeployment input type) used to get a
// scaffolded lifecycle test that called the hand-written name, because the
// emitter dropped its factory but the test template still named it.
//
// This runs both halves: the scaffolded caller and the emitted factories
// file must agree on one name, and the factories file must declare nothing
// the package already declares.
//
// Mutation that fails it: make GenerateCRUDTests ignore CreateFactoryName
// (the caller binds the owned type), or resolve the emitter's name from
// anything but the package's hand-written declarations.
func TestEntityFactories_CallerAndEmitterAgreeOnAnOccupiedName(t *testing.T) {
	owned := "package orders\n\ntype NewCreateWidgetRequest struct{ Name string }\n"
	project, dir := writeHandlerFiles(t, map[string]string{"service.go": owned})

	entity := EntityDef{Name: "Widget", TableName: "widgets", PkField: "id", PkGoType: "string", Fields: []EntityField{{Name: "id", GoName: "Id", ProtoType: "string", GoType: "string", Kind: FieldKindScalar}}}
	svc := ServiceDef{Name: "OrdersService", GoPackage: "example.com/test/pb", Messages: map[string][]MessageFieldDef{"Widget": {{Name: "id", ProtoType: "string"}}, "CreateWidgetRequest": {}}}
	methods := []CRUDMethod{
		{Method: MethodTemplateData{Name: "CreateWidget", InputType: "CreateWidgetRequest", OutputType: "CreateWidgetResponse"}, Entity: entity, Operation: "create"},
		{Method: MethodTemplateData{Name: "GetWidget", InputType: "GetWidgetRequest", OutputType: "GetWidgetResponse"}, Entity: entity, Operation: "get"},
	}
	for _, cm := range methods {
		svc.Methods = append(svc.Methods, Method{Name: cm.Method.Name, InputType: cm.Method.InputType, OutputType: cm.Method.OutputType})
	}
	if _, err := GenerateCRUDTests(svc, methods, "example.com/test", project, nil); err != nil {
		t.Fatal(err)
	}
	caller, err := os.ReadFile(filepath.Join(dir, "handlers_crud_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	called := regexp.MustCompile(`orders\.(\w*CreateWidgetRequest\w*)\(t, db, 0`).FindStringSubmatch(string(caller))
	if called == nil {
		t.Fatalf("the lifecycle test calls no create-request factory:\n%s", caller)
	}
	if called[1] != "ForgeNewCreateWidgetRequest" {
		t.Fatalf("the lifecycle test calls %s, want ForgeNewCreateWidgetRequest (NewCreateWidgetRequest is a type the package declares)", called[1])
	}

	group := factoryGroup{
		pkg: "orders", pbImport: "example.com/test/pb",
		creates: []createRequestSpec{{funcName: "NewCreateWidgetRequest", inputType: "CreateWidgetRequest", entity: "Widget", failure: "fixture"}},
	}
	group, notes := dropCollidingFactories(group, handWrittenDecls(dir, "orders"))
	if len(notes) != 1 || !strings.Contains(notes[0], "ForgeNewCreateWidgetRequest") {
		t.Errorf("the rename is not reported: %q", notes)
	}
	out := string(renderEntityFactoryFile("example.com/test/internal/db", group))
	if !strings.Contains(out, "func "+called[1]+"(") {
		t.Fatalf("the emitter does not declare the name the caller uses (%s):\n%s", called[1], out)
	}

	declared := map[string]bool{}
	for _, src := range []string{owned, out} {
		f, err := parser.ParseFile(token.NewFileSet(), "x.go", src, 0)
		if err != nil {
			t.Fatalf("%v\n%s", err, src)
		}
		for _, d := range f.Decls {
			var names []string
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil {
					names = append(names, d.Name.Name)
				}
			case *ast.GenDecl:
				for _, sp := range d.Specs {
					switch sp := sp.(type) {
					case *ast.TypeSpec:
						names = append(names, sp.Name.Name)
					case *ast.ValueSpec:
						for _, n := range sp.Names {
							names = append(names, n.Name)
						}
					}
				}
			}
			for _, n := range names {
				if declared[n] {
					t.Errorf("%s is declared twice across the owned file and the factories file", n)
				}
				declared[n] = true
			}
		}
	}

	// Forge's own previous output must not push the name on to the next
	// candidate: the choice reads only what the package declares by hand.
	if err := os.WriteFile(filepath.Join(dir, entityFactoryFile), []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	again, _ := dropCollidingFactories(factoryGroup{creates: []createRequestSpec{{funcName: "NewCreateWidgetRequest"}}}, handWrittenDecls(dir, "orders"))
	if got := again.creates[0].funcName; got != "ForgeNewCreateWidgetRequest" {
		t.Errorf("a second generate chose %s: the name is not stable", got)
	}
}
