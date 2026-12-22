package codegen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/config"
)

// Two services with one short name in different proto packages share
// internal/handlers/<pkg>/ and g.Svc<Name>(). Generate used to scaffold one
// into the other's package and then fail in the composition graph naming
// neither proto; the check refuses the pair by name first.
func TestCheckServiceNameCollisions(t *testing.T) {
	run := ServiceDef{Name: "RunService", Package: "reliant.v1", ProtoFile: "reliant/v1/run.proto"}
	engineRun := ServiceDef{Name: "RunService", Package: "reliant.engine.v1", ProtoFile: "reliant/engine/v1/run.proto"}
	other := ServiceDef{Name: "ChatService", Package: "reliant.v1", ProtoFile: "reliant/v1/chat.proto"}

	if err := CheckServiceNameCollisions([]ServiceDef{run, other, {Name: "EngineRunService", Package: "reliant.engine.v1", ProtoFile: "reliant/engine/v1/run.proto"}}); err != nil {
		t.Fatalf("distinct short names refused: %v", err)
	}

	err := CheckServiceNameCollisions([]ServiceDef{run, other, engineRun})
	if err == nil {
		t.Fatal("two RunServices in different packages were not refused")
	}
	for _, want := range []string{
		"internal/handlers/run/",
		"reliant.v1.RunService (reliant/v1/run.proto)",
		"reliant.engine.v1.RunService (reliant/engine/v1/run.proto)",
		"RunService → EngineRunService",
		"// " + ProtoMarkerUnmanaged,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not say %q:\n%v", want, err)
		}
	}
	if strings.Contains(err.Error(), "ChatService") {
		t.Errorf("error names a service that does not collide:\n%v", err)
	}

	// "Run" and "RunService" trim to the same package too.
	if err := CheckServiceNameCollisions([]ServiceDef{run, {Name: "Run", Package: "acme.v1", ProtoFile: "acme/v1/run.proto"}}); err == nil {
		t.Error("Run and RunService share internal/handlers/run/ but were not refused")
	}
}

func TestServiceDefGenName(t *testing.T) {
	for _, tc := range []struct{ name, codegen, want string }{
		{"RunService", "", "RunService"},
		{"RunService", "EngineRun", "EngineRunService"},
		{"RunService", "EngineRunService", "EngineRunService"},
		{"Run", "EngineRun", "EngineRunService"},
	} {
		svc := ServiceDef{Name: tc.name, CodegenName: tc.codegen}
		if got := svc.GenName(); got != tc.want {
			t.Errorf("GenName(Name=%q, CodegenName=%q) = %q, want %q", tc.name, tc.codegen, got, tc.want)
		}
	}
}

func TestCheckServiceNameCollisions_CodegenName(t *testing.T) {
	run := ServiceDef{Name: "RunService", Package: "reliant.v1", ProtoFile: "reliant/v1/run.proto"}
	engineRun := ServiceDef{Name: "RunService", Package: "reliant.engine.v1", ProtoFile: "reliant/engine/v1/run.proto"}
	chat := ServiceDef{Name: "ChatService", Package: "reliant.v1", ProtoFile: "reliant/v1/chat.proto"}

	t.Run("codegen_name on one of the pair separates them", func(t *testing.T) {
		withName := engineRun
		withName.CodegenName = "EngineRun"
		if err := CheckServiceNameCollisions([]ServiceDef{run, chat, withName}); err != nil {
			t.Fatalf("pair separated by codegen_name refused: %v", err)
		}
		withName.CodegenName = "EngineRunService"
		if err := CheckServiceNameCollisions([]ServiceDef{run, withName}); err != nil {
			t.Fatalf("codegen_name with the Service suffix refused: %v", err)
		}
	})

	t.Run("still-colliding error names codegen_name as the fix", func(t *testing.T) {
		err := CheckServiceNameCollisions([]ServiceDef{run, engineRun})
		if err == nil {
			t.Fatal("two RunServices were not refused")
		}
		for _, want := range []string{"codegen_name", "option (forge.v1.service) = {codegen_name:"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error does not say %q:\n%v", want, err)
			}
		}
	})

	t.Run("equal codegen_names collide and the error shows each", func(t *testing.T) {
		a, b := run, engineRun
		a.CodegenName, b.CodegenName = "Shared", "Shared"
		err := CheckServiceNameCollisions([]ServiceDef{a, b})
		if err == nil {
			t.Fatal("two services with one codegen_name were not refused")
		}
		if !strings.Contains(err.Error(), `codegen_name "Shared"`) || !strings.Contains(err.Error(), "internal/handlers/shared/") {
			t.Errorf("error does not name the shared codegen_name and package:\n%v", err)
		}
	})

	t.Run("invalid codegen_name is refused", func(t *testing.T) {
		for _, bad := range []string{"engine_run", "lower", "Service", "Engine-Run", "Engine Run", "1Engine", "Engine.Run"} {
			svc := engineRun
			svc.CodegenName = bad
			err := CheckServiceNameCollisions([]ServiceDef{run, svc})
			if err == nil {
				t.Errorf("codegen_name %q was accepted", bad)
				continue
			}
			if !strings.Contains(err.Error(), "codegen_name") || !strings.Contains(err.Error(), "PascalCase") {
				t.Errorf("codegen_name %q: error does not explain the shape:\n%v", bad, err)
			}
		}
	})

	t.Run("codegen_name colliding with another service's proto name is refused", func(t *testing.T) {
		other := ServiceDef{Name: "WidgetService", Package: "reliant.v1", ProtoFile: "reliant/v1/widget.proto", CodegenName: "Chat"}
		err := CheckServiceNameCollisions([]ServiceDef{chat, other})
		if err == nil {
			t.Fatal("codegen_name Chat next to ChatService was not refused")
		}
		for _, want := range []string{"internal/handlers/chat/", "reliant.v1.ChatService", "reliant.v1.WidgetService", `codegen_name "Chat"`} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error does not say %q:\n%v", want, err)
			}
		}
	})
}

// Every per-service surface derives from GenName, so two services sharing a
// proto short name but with one codegen_name get distinct names on each.
func TestGenNameSeparatesPerServiceSurfaces(t *testing.T) {
	method := Method{Name: "GetRun", InputType: "GetRunRequest", OutputType: "GetRunResponse", AuthRequired: true, NoSideEffects: true, MCP: &MethodMCP{OptIn: true}}
	plain := ServiceDef{
		Name: "RunService", Package: "proj.services.run.v1", ProtoFile: "proto/services/run/v1/run.proto",
		GoPackage: "example.com/proj/gen/services/run/v1", PkgName: "runv1", ModulePath: "example.com/proj", Methods: []Method{method},
	}
	engine := ServiceDef{
		Name: "RunService", Package: "proj.engine.v1", ProtoFile: "proto/engine/v1/run.proto", CodegenName: "EngineRun",
		GoPackage: "example.com/proj/gen/engine/v1", PkgName: "enginev1", ModulePath: "example.com/proj", Methods: []Method{method},
	}

	tools, err := MCPTools([]ServiceDef{plain, engine})
	if err != nil {
		t.Fatalf("MCPTools refused the separated pair: %v", err)
	}
	var names []string
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	if got, want := strings.Join(names, ","), "run_get_run,engine_run_get_run"; got != want {
		t.Errorf("MCP tool names = %s, want %s", got, want)
	}
	if _, err := MCPTools([]ServiceDef{plain, {Name: "RunService", Package: "proj.engine.v1", Methods: []Method{method}}}); err == nil {
		t.Error("MCPTools accepted two same-named services' tools with no codegen_name")
	}

	if a, b := MockRelPath(plain), MockRelPath(engine); a != "internal/handlers/mocks/run_mock_gen.go" || b != "internal/handlers/mocks/engine_run_mock_gen.go" {
		t.Errorf("MockRelPath = %q, %q", a, b)
	}

	layout := config.LegacyGoLayout()
	pa, pb := MCPToolsServicePathFor(layout, plain), MCPToolsServicePathFor(layout, engine)
	if pa == pb || !strings.HasSuffix(pa, "mcp_tools_run_gen.go") || !strings.HasSuffix(pb, "mcp_tools_engine_run_gen.go") {
		t.Errorf("MCPToolsServicePathFor = %q, %q", pa, pb)
	}

	if p, g := prepareServiceData(plain, false), prepareServiceData(engine, false); p["MockName"] == g["MockName"] ||
		g["MockName"] != "EngineRunService" || p["MockName"] != "RunService" ||
		g["ServicePackage"] != "engine_run" || p["ServicePackage"] != "run" ||
		g["ProtoServiceName"] != "RunService" || g["ServiceName"] != p["ServiceName"] {
		t.Errorf("template data: plain MockName=%v ServicePackage=%v, engine MockName=%v ServicePackage=%v ProtoServiceName=%v ServiceName=%v",
			p["MockName"], p["ServicePackage"], g["MockName"], g["ServicePackage"], g["ProtoServiceName"], g["ServiceName"])
	}

	mockDir := t.TempDir()
	for _, svc := range []ServiceDef{plain, engine} {
		if _, err := GenerateMock(svc, "", mockDir, nil); err != nil {
			t.Fatalf("GenerateMock(%s): %v", svc.Package, err)
		}
	}
	runMock, err := os.ReadFile(filepath.Join(mockDir, "run_mock_gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	engineMock, err := os.ReadFile(filepath.Join(mockDir, "engine_run_mock_gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(runMock), "type RunServiceMock struct") || !strings.Contains(string(engineMock), "type EngineRunServiceMock struct") {
		t.Errorf("mock type names wrong:\n%s\n---\n%s", runMock, engineMock)
	}
	if strings.Contains(string(engineMock), "type RunServiceMock struct") {
		t.Errorf("engine mock still declares RunServiceMock:\n%s", engineMock)
	}
	// The wire identity (the connect package identifiers) keeps the proto name.
	if !strings.Contains(string(engineMock), "RunServiceHandler") {
		t.Errorf("engine mock lost the wire RunServiceHandler identifier:\n%s", engineMock)
	}
}
