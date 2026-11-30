package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/internal/devstack"
)

// localStackDSNMainK keys its database port the way reliant's dev env does
// (deploy/kcl/dev/ports.k): allocate_port(base, worktree), so a linked
// worktree's stack serves on base + block*100.
const localStackDSNMainK = `import forge
import forge.workloads as fw
import kcl_plugin.forge as fp

_key = option("worktree") or ""
_pg = fp.allocate_port(21040, _key)

output = forge.render(forge.Bundle {
    project = "portblock"
    cluster_target = forge.ClusterTarget {cluster = "k3d-portblock", namespace = "portblock-dev"}
    workloads = [fw.Workload {
        name = "api"
        image = "reg.example.com/portblock"
        env = {DATABASE_URL = "postgres://postgres:postgres@localhost:${_pg}/portblock?sslmode=disable"}
        runtime = forge.OnCluster {target = forge.ClusterTarget {cluster = "k3d-portblock", namespace = "portblock-dev"}}
    }]
})
`

// stackPortState is the bytes of the machine-local port registries a render
// could write: the block registry and the resolve_port store.
func stackPortState(t *testing.T, projectDir string) string {
	t.Helper()
	var out string
	for _, p := range []string{
		filepath.Join(devstack.SharedProjectDir(projectDir), ".forge", "blocks.json"),
		devstack.HostPortsPath(projectDir),
	} {
		b, err := os.ReadFile(p)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		out += p + "\n" + string(b) + "\n"
	}
	return out
}

// A command that dials this checkout's running stack must render the env the
// way `forge env config` does. A bare RenderKCL from a linked worktree
// resolves allocate_port to its base port: the PRIMARY checkout's database,
// which `forge db reset` would then drop. And it must reuse the block env up
// claimed, never claim one of its own.
//
// Mutation that fails it: render with RenderKCL in declaredEnvDSN (the
// pre-fix behaviour) — the DSN names port 21040.
func TestDeclaredEnvDSNResolvesThisWorktreesStack(t *testing.T) {
	if testing.Short() {
		t.Skip("git worktree and native KCL evaluation; runs in task test")
	}
	resetDevStackGlobals(t)
	_, linked := portblockRepo(t)
	writePortblockProject(t, linked, "dev", localStackDSNMainK)

	// `forge env up dev` in the linked worktree claims its block.
	_, restore := activateDevStack(t.Context(), linked, "dev", renderToLaunch, claimNewBlocks)
	launch, err := RenderKCL(t.Context(), linked, "dev")
	restore()
	if err != nil {
		t.Fatal(err)
	}
	launched := declaredDatabaseURLs(launch)
	want := ""
	if len(launched) == 1 {
		want = launched[0]
	}
	if want == "" || want == "postgres://postgres:postgres@localhost:21040/portblock?sslmode=disable" {
		t.Fatalf("launch must have a linked-worktree database port: %v", launched)
	}

	// `forge db reset dev` starts in a new process: nothing armed.
	resetDevStackGlobals(t)
	rememberKCLContext(linked, "dev", kclRenderContext{})
	before := stackPortState(t, linked)

	if got := declaredEnvDSN(t.Context(), linked, "dev"); got != want {
		t.Fatalf("declaredEnvDSN = %q, want this worktree's stack %q", got, want)
	}
	if after := stackPortState(t, linked); after != before {
		t.Fatalf("resolving the DSN wrote the port registries:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// The other half of the contract: in a linked worktree whose stack never
// started there is no block to reuse, and resolving must not claim one.
func TestDeclaredEnvDSNClaimsNoBlockForUnstartedWorktree(t *testing.T) {
	if testing.Short() {
		t.Skip("git worktree and native KCL evaluation; runs in task test")
	}
	resetDevStackGlobals(t)
	_, linked := portblockRepo(t)
	writePortblockProject(t, linked, "dev", localStackDSNMainK)
	rememberKCLContext(linked, "dev", kclRenderContext{})
	before := stackPortState(t, linked)

	got := declaredEnvDSN(t.Context(), linked, "dev")
	if want := fmt.Sprintf("postgres://postgres:postgres@localhost:%d/portblock?sslmode=disable", 21040); got != want {
		t.Fatalf("declaredEnvDSN = %q, want the base-port preview %q", got, want)
	}
	if after := stackPortState(t, linked); after != before {
		t.Fatalf("resolving the DSN claimed a port block:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}
