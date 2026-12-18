package codemod

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/codegen"
)

func writeFactoryServiceInventory(t *testing.T, dir string, inputs ...string) {
	t.Helper()
	svc := codegen.ServiceDef{Name: "WidgetService"}
	for i, input := range inputs {
		svc.Methods = append(svc.Methods, codegen.Method{Name: "CreateWidget" + strconv.Itoa(i), InputType: input})
	}
	src, err := json.Marshal(codegen.ForgeDescriptor{Services: []codegen.ServiceDef{svc}})
	if err != nil {
		t.Fatal(err)
	}
	tfWrite(t, dir, codegen.DescriptorFileFor("widget.proto"), string(src))
}

func TestCRUDRequestFactoriesUpgrade(t *testing.T) {
	for _, file := range []string{"handlers_crud_test.go", "handlers_crud_widget_test.go"} {
		t.Run(file, func(t *testing.T) {
			dir := t.TempDir()
			tfWrite(t, dir, "go.mod", "module example.com/app\n\ngo 1.26\n")
			writeFactoryServiceInventory(t, dir, "CreateWidgetRequest", "CreateWidgetRequest2", "CreateOauth2tokenRequest")
			tfWrite(t, dir, "internal/handlers/widget/handlers.go", `package widget
 type NewCreateWidgetRequest struct{}
 var ForgeNewCreateWidgetRequest = 1
 var NewCreateWidgetRequest2 = 1
 func NewCreateOauth2TokenRequest() {}
 func NewTestWidget(t, options any) {}
 func NewMigratedTestDB(t any) {}
 func NewCustomSetup(t any) {}
 `)
			rel := "internal/handlers/widget/" + file
			src := `package widget_test
 import w "example.com/app/internal/handlers/widget"
 func TestCRUD_Widget_Lifecycle(t *testing.T) {
  db := w.NewMigratedTestDB(t)
  svc := w.NewTestWidget(t, w.WithDB(db))
  w.NewCustomSetup(t)
  first := w.NewCreateWidgetRequest(t, db, 0)
  second := w.NewCreateWidgetRequest(t, db, 1, w.FactoryOwner("user"))
  other := w.NewCreateWidgetRequest2(t, db, 0)
  normalized := w.NewCreateOauth2TokenRequest(t, db, 0)
  _ = first; _ = second; _ = other; _ = normalized
 }
 func TestCustom(t *testing.T) { w.NewCreateWidgetRequest(t, db, 0) }
 `
			tfWrite(t, dir, rel, src)
			dry := runFix(t, dir, "crud-request-factories", false)
			if len(dry.Rewrites) != 1 || tfRead(t, dir, rel) != src {
				t.Fatal("dry run did not advise without writing", dry)
			}
			rep := runFix(t, dir, "crud-request-factories", true)
			got := tfRead(t, dir, rel)
			if len(rep.Rewrites) != 1 || len(rep.Next) != 0 {
				t.Fatal(rep)
			}
			if strings.Count(got, "w.Forge2_NewCreateWidgetRequest(") != 2 || !strings.Contains(got, "w.ForgeNewCreateWidgetRequest2(t, db, 0)") {
				t.Fatal(got)
			}
			if !strings.Contains(got, "w.ForgeNewCreateOauth2TokenRequest(t, db, 0)") {
				t.Fatal("did not migrate Go-normalized factory name", got)
			}
			for _, setup := range []string{"w.NewMigratedTestDB(t)", "w.NewTestWidget(t, w.WithDB(db))", "w.NewCustomSetup(t)"} {
				if !strings.Contains(got, setup) {
					t.Fatal("rewrote setup helper", got)
				}
			}
			if !strings.Contains(got, "func TestCustom(t *testing.T) { w.NewCreateWidgetRequest(t, db, 0) }") {
				t.Fatal("rewrote unrelated test")
			}
			if again := runFix(t, dir, "crud-request-factories", true); len(again.Rewrites) != 0 || len(again.Next) != 0 {
				t.Fatal("not idempotent", again)
			}
		})
	}
}

func TestCRUDInputFactoriesUpgrade(t *testing.T) {
	for _, file := range []string{"handlers_crud_test.go", "handlers_crud_widget_test.go"} {
		for _, edited := range []bool{false, true} {
			t.Run(file+"/edited="+strconv.FormatBool(edited), func(t *testing.T) {
				dir := t.TempDir()
				tfWrite(t, dir, "go.mod", "module example.com/app\n\ngo 1.26\n")
				writeFactoryServiceInventory(t, dir, "WidgetInput")
				tfWrite(t, dir, "internal/handlers/widget/handlers.go", "package widget\nfunc NewWidgetInput() {}\n")
				rel := "internal/handlers/widget/" + file
				call := "w.NewWidgetInput(t, db, 0)"
				if edited {
					call = "w.NewWidgetInput(t, customDB, 0)"
				}
				src := `package widget_test
import w "example.com/app/internal/handlers/widget"
func TestCRUD_Widget_Lifecycle(t *testing.T) {
 _ = ` + call + `
}
`
				tfWrite(t, dir, rel, src)
				rep := runFix(t, dir, "crud-request-factories", true)
				got := tfRead(t, dir, rel)
				if edited {
					if len(rep.Next) != 1 || len(rep.Rewrites) != 0 || got != src {
						t.Fatal("edited call must be reported without rewriting", rep, got)
					}
					return
				}
				if len(rep.Next) != 0 || len(rep.Rewrites) != 1 || !strings.Contains(got, "w.ForgeNewWidgetInput(t, db, 0)") {
					t.Fatal(rep, got)
				}
				if again := runFix(t, dir, "crud-request-factories", true); len(again.Rewrites) != 0 || len(again.Next) != 0 {
					t.Fatal("not idempotent", again)
				}
			})
		}
	}
}

func TestCRUDRequestFactoriesManualEdits(t *testing.T) {
	dir := t.TempDir()
	tfWrite(t, dir, "go.mod", "module example.com/app\n\ngo 1.26\n")
	writeFactoryServiceInventory(t, dir, "CreateWidgetRequest")
	tfWrite(t, dir, "internal/handlers/widget/handlers.go", "package widget\ntype NewCreateWidgetRequest struct{}\n")
	rel := "internal/handlers/widget/handlers_crud_test.go"
	src := `package widget_test
 import "example.com/app/internal/handlers/widget"
 func TestCRUD_Widget_Lifecycle(t *testing.T) {
  factory := widget.NewCreateWidgetRequest
  factory(t, customDB, 0)
 }
 `
	tfWrite(t, dir, rel, src)
	rep := runFix(t, dir, "crud-request-factories", true)
	if len(rep.Next) != 1 || len(rep.Rewrites) != 0 || tfRead(t, dir, rel) != src {
		t.Fatal(rep)
	}
}
