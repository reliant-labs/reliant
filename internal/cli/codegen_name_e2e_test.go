//go:build e2e

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const codegenNameRunProto = `syntax = "proto3";

package services.run.v1;

import "forge/v1/forge.proto";

option go_package = "example.com/cgapp/gen/services/run/v1;runv1";

// RunService is the product's run service.
service RunService {
  option (forge.v1.service) = {
    name: "RunService"
    version: "1.0.0"
    description: "run service"
  };

  rpc GetRun(GetRunRequest) returns (GetRunResponse) {
    option idempotency_level = NO_SIDE_EFFECTS;
    option (forge.v1.method) = {mcp: true};
  }
}

message GetRunRequest { string id = 1; }
message GetRunResponse { string status = 1; }
`

// engineRunProto declares the same short service name in another proto
// package; codegenOption is the (forge.v1.service) option's extra field.
func engineRunProto(codegenOption string) string {
	return `syntax = "proto3";

package engine.v1;

import "forge/v1/forge.proto";

option go_package = "example.com/cgapp/gen/engine/v1;enginev1";

// RunService is the engine's run service.
service RunService {
  option (forge.v1.service) = {
    name: "RunService"
    version: "1.0.0"
    description: "engine run service"` + codegenOption + `
  };

  rpc GetRun(GetRunRequest) returns (GetRunResponse) {
    option idempotency_level = NO_SIDE_EFFECTS;
    option (forge.v1.method) = {mcp: true};
  }
}

message GetRunRequest { string id = 1; }
message GetRunResponse { string status = 1; }
`
}

// newCodegenNameProject is a project with the scaffolded `run` service and,
// beside it, a second RunService in proto package engine.v1.
func newCodegenNameProject(t *testing.T, forgeBin, engineProto string) string {
	t.Helper()
	dir := t.TempDir()
	runCmd(t, dir, forgeBin, "project", "new", "cgapp", "--mod", "example.com/cgapp", "--service", "run", "--frontend", "web")
	root := filepath.Join(dir, "cgapp")
	addCorpusForgePkgReplace(t, root)
	writeFileE2E(t, filepath.Join(root, "proto", "services", "run", "v1", "run.proto"), codegenNameRunProto)
	writeFileE2E(t, filepath.Join(root, "proto", "engine", "v1", "run.proto"), engineProto)
	return root
}

func globOneE2E(t *testing.T, pattern string) string {
	t.Helper()
	matches, err := filepath.Glob(pattern)
	if err != nil || len(matches) != 1 {
		t.Fatalf("want exactly one match for %s, got %v (err %v)", pattern, matches, err)
	}
	return matches[0]
}

// Two RunServices in different proto packages share one short name, and
// forge derives every generated name from it. With
// (forge.v1.service).codegen_name on one they generate side by side — handler
// packages, mocks, hooks, MCP tools, runtime names — and build; with neither
// naming itself apart, generate refuses and names codegen_name as the fix.
func TestE2ENightlyCodegenNameSeparatesSameNamedServices(t *testing.T) {
	t.Parallel()
	requireTool(t, "node", "npm")
	forgeBin := buildforgeBinary(t)

	t.Run("codegen_name separates the pair", func(t *testing.T) {
		root := newCodegenNameProject(t, forgeBin, engineRunProto(`
    codegen_name: "EngineRun"`))
		runCmd(t, root, forgeBin, "scaffold")
		runCmd(t, root, forgeBin, "generate")

		// Handler packages: one per generated name.
		assertPathExistsE2E(t, filepath.Join(root, "internal", "handlers", "run"))
		assertPathExistsE2E(t, filepath.Join(root, "internal", "handlers", "engine_run"))

		// Mocks: two files, two distinct mock types.
		runMock := readFileE2E(t, filepath.Join(root, "internal", "handlers", "mocks", "run_mock_gen.go"))
		engineMock := readFileE2E(t, filepath.Join(root, "internal", "handlers", "mocks", "engine_run_mock_gen.go"))
		if !strings.Contains(runMock, "type RunServiceMock struct") || !strings.Contains(engineMock, "type EngineRunServiceMock struct") {
			t.Errorf("mock types are not distinct:\nrun mock:\n%s\nengine mock:\n%s", runMock, engineMock)
		}

		// Frontend hooks: one file per generated name.
		hooks := filepath.Join(root, "frontends", "web", "src", "hooks")
		assertPathExistsE2E(t, filepath.Join(hooks, "run-service-hooks_gen.ts"))
		assertPathExistsE2E(t, filepath.Join(hooks, "engine-run-service-hooks_gen.ts"))

		// MCP: two tool files, tool names derived from the generated names.
		mcpRun := readFileE2E(t, globOneE2E(t, filepath.Join(root, "internal", "middleware", "mcp_tools_run_gen.go")))
		mcpEngine := readFileE2E(t, globOneE2E(t, filepath.Join(root, "internal", "middleware", "mcp_tools_engine_run_gen.go")))
		if !strings.Contains(mcpRun, `"run_get_run"`) || strings.Contains(mcpRun, `"engine_run_get_run"`) {
			t.Errorf("mcp_tools_run_gen.go tool names wrong:\n%s", mcpRun)
		}
		if !strings.Contains(mcpEngine, `"engine_run_get_run"`) {
			t.Errorf("mcp_tools_engine_run_gen.go tool names wrong:\n%s", mcpEngine)
		}
		// The wire identity is unchanged: both keep the proto's procedure path.
		if !strings.Contains(mcpEngine, "enginev1connect.RunServiceGetRunProcedure") || !strings.Contains(mcpRun, "runv1connect.RunServiceGetRunProcedure") {
			t.Errorf("MCP tools lost their proto procedure paths:\n%s\n---\n%s", mcpRun, mcpEngine)
		}

		// Composition: two distinct runtime names / accessors in the generated app wiring.
		var wiring strings.Builder
		for _, rel := range []string{"inventory_gen.go", "inject_gen.go", "graph_gen.go", "compose.go"} {
			if b, err := os.ReadFile(filepath.Join(root, "internal", "app", rel)); err == nil {
				wiring.Write(b)
			}
		}
		for _, want := range []string{"engine-run", "newEngineRun", "g.EngineRun()", "newRun", "g.Run()"} {
			if !strings.Contains(wiring.String(), want) {
				t.Errorf("internal/app wiring does not mention %q:\n%s", want, wiring.String())
			}
		}

		runCmd(t, root, "go", "build", "./...")

		// A second generate is a fixed point: nothing re-collides or churns.
		runCmd(t, root, forgeBin, "generate")
		runCmd(t, root, "go", "build", "./...")
	})

	t.Run("no codegen_name is refused naming it", func(t *testing.T) {
		root := newCodegenNameProject(t, forgeBin, engineRunProto(""))
		out, err := runCmdAllowFail(t, root, forgeBin, "generate")
		if err == nil {
			t.Fatalf("generate accepted two RunServices with no codegen_name:\n%s", out)
		}
		for _, want := range []string{"codegen_name", "internal/handlers/run/", "engine.v1.RunService"} {
			if !strings.Contains(out, want) {
				t.Errorf("generate's refusal does not say %q:\n%s", want, out)
			}
		}
	})
}
