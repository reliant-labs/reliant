//go:build e2e

package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Exercises the real command and frontend discovery, rather than an assembled
// pipeline context. The frontend and its routing seam are adopted, not scaffolded.
func TestE2ENightlyImportedWorkspaceAdoptedVite(t *testing.T) {
	requireTool(t, "buf", "node")
	runtimeDir := filepath.Join(findRepoRoot(t), "web-runtime")
	deps := filepath.Join(runtimeDir, "node_modules")
	for _, rel := range []string{"node_modules/.bin/protoc-gen-es", "node_modules/typescript/bin/tsc", "dist/service-hooks.d.ts", "dist/transport-scope.d.ts"} {
		if _, err := os.Stat(filepath.Join(runtimeDir, rel)); err != nil {
			t.Fatalf("fixture dependency %s: run npm ci --prefix web-runtime before this test: %v", rel, err)
		}
	}
	forgeBin := buildforgeBinary(t)
	// The spawned scaffold must honor its own source bridge even if the test
	// was built outside the parent checkout's Go workspace.
	t.Setenv("GOWORK", "auto")
	dir := t.TempDir()
	runCmd(t, dir, forgeBin, "project", "new", "adoptws", "--mod", "example.com/adoptws", "--service", "users", "--frontend-workspaces")
	projectDir := filepath.Join(dir, "adoptws")
	addCorpusForgePkgReplace(t, projectDir)
	writeAdoptedWorkspaceService(t, projectDir)
	// A project scaffolded without a frontend has no workspace root yet.
	writeFileE2E(t, filepath.Join(projectDir, "pnpm-workspace.yaml"), "packages:\n  - 'frontends/*'\n  - 'packages/*'\n")
	app := filepath.Join(projectDir, "frontends/web")
	writeFileE2E(t, filepath.Join(app, "vite.config.ts"), "export default {};\n")
	writeFileE2E(t, filepath.Join(app, "package.json"), adoptedWorkspacePackage)
	writeFileE2E(t, filepath.Join(app, "tsconfig.json"), adoptedWorkspaceTSConfig)
	writeFileE2E(t, filepath.Join(app, "src/consumer.ts"), adoptedWorkspaceConsumer)
	// Link the pinned toolchain only for Forge's local buf plugin lookup.
	// The consumer resolves dependencies by package exports from node_modules
	// below; it never aliases the shared hooks or descriptors to test doubles.
	linkAdoptedWorkspace(t, filepath.Join(deps, ".bin"), filepath.Join(app, "node_modules/.bin"))
	linkAdoptedWorkspaceDependencies(t, projectDir, runtimeDir)
	importedDescriptor := generateAdoptedWorkspaceImportedTS(t, projectDir)

	seam := filepath.Join(app, "src/lib/connect.ts")
	writeFileE2E(t, seam, adoptedWorkspaceConnect)
	starter := filepath.Join(app, "src/hooks/other/foo-service-hooks.test.tsx")
	var previous string
	for i := 0; i < 2; i++ {
		runCmd(t, projectDir, forgeBin, "generate", "--no-cache")
		hooks := readFileE2E(t, filepath.Join(app, "src/hooks/other/foo-service-hooks_gen.ts"))
		if !strings.Contains(hooks, `serviceKeys("other.v1.FooService")`) {
			t.Fatalf("missing imported hooks: %s", hooks)
		}
		if i > 0 && hooks != previous {
			t.Fatal("second generation changed imported hooks")
		}
		previous = hooks
		if got := readFileE2E(t, seam); got != adoptedWorkspaceConnect {
			t.Fatal("owned connect seam changed")
		}
		assertWorkspacePathAbsent(t, app, "src/lib/test-utils.tsx")
		if _, err := os.Stat(starter); !os.IsNotExist(err) {
			t.Fatalf("unexpected scaffolded imported starter: %v", err)
		}
		if got := readFileE2E(t, filepath.Join(app, "src/gen/other/other/v1/foo_pb.ts")); got != importedDescriptor {
			t.Fatal("app-owned imported descriptor changed")
		}
	}
	if _, err := os.Stat(filepath.Join(projectDir, "packages/hooks/src/generated/other")); !os.IsNotExist(err) {
		t.Fatalf("imported shared hooks exist: %v", err)
	}
	runCmd(t, app, "node", filepath.Join(deps, "typescript/bin/tsc"), "--noEmit", "-p", "tsconfig.json")
}

func writeAdoptedWorkspaceService(t *testing.T, projectDir string) {
	t.Helper()
	protoPath := filepath.Join(projectDir, "proto/services/users/v1/users.proto")
	proto := readFileE2E(t, protoPath)
	const marker = "  // TODO: Add your RPC methods here."
	if !strings.Contains(proto, marker) {
		t.Fatalf("cannot seed adopted workspace service: starter %s lacks %q", protoPath, marker)
	}
	proto = strings.Replace(proto, marker, `  rpc GetGreeting(GetGreetingRequest) returns (GetGreetingResponse) {
    option idempotency_level = NO_SIDE_EFFECTS;
  }`, 1)
	proto += "\nmessage GetGreetingRequest { string name = 1; }\nmessage GetGreetingResponse { string greeting = 1; }\n"
	writeFileE2E(t, protoPath, proto)
}

func generateAdoptedWorkspaceImportedTS(t *testing.T, projectDir string) string {
	t.Helper()
	module := filepath.Join(projectDir, "vendor/other")
	writeFileE2E(t, filepath.Join(module, "buf.yaml"), "version: v2\n")
	writeFileE2E(t, filepath.Join(module, "other/v1/foo.proto"), `syntax = "proto3";
package other.v1;
message GetThingRequest { string id = 1; }
message GetThingResponse { string name = 1; }
service FooService {
  rpc GetThing(GetThingRequest) returns (GetThingResponse) {
    option idempotency_level = NO_SIDE_EFFECTS;
  }
}
`)
	// This template is owned and invoked by the adopted app. Forge's public
	// generation uses only the shared project template, not this one.
	const appRel = "../../frontends/web"
	out := filepath.Join(appRel, "src/gen/other")
	plugin := appRel + "/node_modules/.bin/protoc-gen-es"
	writeFileE2E(t, filepath.Join(module, "buf.gen.yaml"), fmt.Sprintf(`version: v2
plugins:
  - local: %q
    out: %q
    opt:
      - target=ts
      - import_extension=.js
`, plugin, filepath.ToSlash(out)))
	runCmd(t, module, "buf", "generate")
	return readFileE2E(t, filepath.Join(module, out, "other/v1/foo_pb.ts"))
}

func linkAdoptedWorkspace(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// Use workspace-style package links and the actual package export maps. No
// consumer install or floating registry versions are needed during the test.
func linkAdoptedWorkspaceDependencies(t *testing.T, projectDir, runtimeDir string) {
	t.Helper()
	root := filepath.Join(projectDir, "node_modules")
	for _, pkg := range []string{"@bufbuild", "@connectrpc", "@tanstack", "@types", "react"} {
		linkAdoptedWorkspace(t, filepath.Join(runtimeDir, "node_modules", pkg), filepath.Join(root, pkg))
	}
	linkAdoptedWorkspace(t, runtimeDir, filepath.Join(root, "@reliantlabs/forge-web-runtime"))
	for _, pkg := range []string{"api", "hooks"} {
		linkAdoptedWorkspace(t, filepath.Join(projectDir, "packages", pkg), filepath.Join(root, "@adoptws", pkg))
	}
}

const adoptedWorkspacePackage = `{
  "name": "adopted-web",
  "private": true,
  "type": "module",
  "dependencies": {
    "@adoptws/hooks": "workspace:*",
    "@bufbuild/protobuf": "^2.5.0",
    "@connectrpc/connect": "^2.0.0",
    "@connectrpc/connect-web": "^2.3.0",
    "@reliantlabs/forge-web-runtime": "^0.14.0",
    "@tanstack/react-query": "^5.62.0",
    "react": "^19.0.0"
  },
  "forge": {
    "imported_hooks": [{"proto_root":"../../vendor/other","gen_dir":"other","services":["other.v1.FooService"]}]
  }
}`

const adoptedWorkspaceTSConfig = `{
  "compilerOptions": {
    "target": "ES2022",
    "module": "ESNext",
    "moduleResolution": "Bundler",
    "strict": true,
    "skipLibCheck": true,
    "paths": {"@/*": ["./src/*"]}
  },
  "include": ["src/consumer.ts"]
}`

const adoptedWorkspaceConnect = `import type { DescService } from "@bufbuild/protobuf";
import { createClient, type Client } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { setApiTransport } from "@adoptws/hooks";

const projectTransport = createConnectTransport({ baseUrl: "https://project.example.invalid" });
const importedTransport = createConnectTransport({ baseUrl: "https://other.example.invalid" });
setApiTransport(projectTransport);

export function connectClient<S extends DescService>(service: S): Client<S> {
  if (service.typeName === "other.v1.FooService") return createClient(service, importedTransport);
  throw new Error("No adopted app route for " + service.typeName);
}
`

const adoptedWorkspaceConsumer = `import "@/lib/connect";
import { useGetGreeting } from "@adoptws/hooks";
import { useGetThing } from "@/hooks/other/foo-service-hooks_gen";

// The asserted types cross the real generated packages and both descriptors.
// No runtime request is sent by tsc; transport behavior is tested separately.
export function useWorkspaceGreeting(name: string, id: string) {
  const project = useGetGreeting({ name });
  const imported = useGetThing({ id });
  const greeting: string | undefined = project.data?.greeting;
  const thing: string | undefined = imported.data?.name;
  return { greeting, thing };
}
`
