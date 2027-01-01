package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

func TestStackPreviewKeysBelongToActiveWorktree(t *testing.T) {
	if testing.Short() {
		t.Skip("git worktree and native KCL evaluation; runs in task test")
	}
	for _, tc := range []struct {
		name, key string
		refuse    bool
	}{
		{"active-git-facts", `option("worktree") or ""`, true},
		{"custom-key", `"custom-service"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetDevStackGlobals(t)
			_, linked := portblockRepo(t)
			main := strings.Replace(localStackDSNMainK, `option("worktree") or ""`, tc.key, 1)
			writePortblockProject(t, linked, "dev", main)
			before := stackPortState(t, linked)
			_, stack, err := readEnvStackEntities(t.Context(), linked, "dev")
			if err != nil {
				t.Fatal(err)
			}
			if (stack != nil) != tc.refuse {
				t.Fatalf("unstarted stack = %+v, want refusal %v", stack, tc.refuse)
			}
			if stack != nil && (len(stack.Previews) != 1 || stack.Previews[0].Key != devstack.Resolve(linked).Worktree) {
				t.Fatalf("preview must belong to active git worktree: %+v", stack)
			}
			if after := stackPortState(t, linked); after != before {
				t.Fatal("inspect render wrote port registries")
			}
		})
	}
}

func TestStackPreviewChildPreservesExplicitSelection(t *testing.T) {
	if testing.Short() {
		t.Skip("git worktree and native KCL evaluation; runs in task test")
	}
	resetDevStackGlobals(t)
	_, linked := portblockRepo(t)
	writePortblockProject(t, linked, "dev", localStackDSNMainK)
	_, restore := activateDevStack(t.Context(), linked, "dev", renderToLaunch, inspectBlocks)
	defer restore()
	selected := devstack.Options{Worktree: "explicit-selection", Branch: "selected-branch"}
	if selected.Worktree == devstack.Resolve(linked).Worktree {
		t.Fatal("fixture must differ from automatic resolution")
	}
	devstack.SetActive(selected)
	rec := &blockPreviews{}
	before := stackPortState(t, linked)
	entities, err := RenderKCLWith(withBlockPreviews(t.Context(), rec), linked, "dev", nil)
	if err != nil {
		t.Fatal(err)
	}
	if urls := declaredDatabaseURLs(entities); len(urls) != 1 || !strings.Contains(urls[0], ":21040/") {
		t.Fatalf("expected preview DSN, got %v", urls)
	}
	if previews := rec.all(); len(previews) != 1 || previews[0].Key != selected.Worktree || previews[0].Base != 21040 {
		t.Fatalf("child previewed %+v, want parent's selection %+v", previews, selected)
	}
	if after := stackPortState(t, linked); after != before {
		t.Fatal("inspect render wrote port registries")
	}
}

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
// started there is no block to reuse, and resolving must not claim one. The
// base-port preview the render falls back to is the PRIMARY checkout's
// database, so a command that dials it must refuse, with the typed error, and
// still claim nothing.
//
// Mutation that fails it: make unstartedStack.previewsDSN answer false (the
// #3152 behaviour) — declaredEnvStackDSN returns the preview with no error.
func TestDeclaredEnvDSNRefusesUnstartedWorktree(t *testing.T) {
	if testing.Short() {
		t.Skip("git worktree and native KCL evaluation; runs in task test")
	}
	resetDevStackGlobals(t)
	_, linked := portblockRepo(t)
	writePortblockProject(t, linked, "dev", localStackDSNMainK)
	rememberKCLContext(linked, "dev", kclRenderContext{})
	before := stackPortState(t, linked)

	preview := fmt.Sprintf("postgres://postgres:postgres@localhost:%d/portblock?sslmode=disable", 21040)
	got, err := declaredEnvStackDSN(t.Context(), linked, "dev")
	var notStarted *stackNotStartedError
	if !errors.As(err, &notStarted) {
		t.Fatalf("declaredEnvStackDSN = %q, %v; want a *stackNotStartedError for the base-port preview", got, err)
	}
	if got != preview {
		t.Errorf("declaredEnvStackDSN = %q, want the preview %q beside the refusal", got, preview)
	}
	if len(notStarted.Ports) != 1 || notStarted.Ports[0] != 21040 || len(notStarted.Keys) != 1 || notStarted.Keys[0] == "" {
		t.Errorf("refusal = %+v, want the one keyed port 21040", notStarted)
	}
	for _, want := range []string{"has not been started", "env up dev", "--dsn"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal must say %q; got: %v", want, err)
		}
	}
	// The denylist reading (db analyze) still sees the preview.
	if d := declaredEnvDSN(t.Context(), linked, "dev"); d != preview {
		t.Errorf("declaredEnvDSN = %q, want %q", d, preview)
	}

	// With no --dsn, and with only an ambient $DATABASE_URL, resolving
	// refuses; an explicit --dsn reconciles against the preview as before.
	if _, err := resolveEnvDSN(t.Context(), "", linked, "dev"); !errors.As(err, &notStarted) {
		t.Errorf("resolveEnvDSN with no --dsn = %v, want the refusal", err)
	}
	t.Setenv("DATABASE_URL", preview)
	if _, err := resolveEnvDSN(t.Context(), "", linked, "dev"); !errors.As(err, &notStarted) {
		t.Errorf("resolveEnvDSN with $DATABASE_URL = %v, want the refusal", err)
	}
	if dsn, err := resolveEnvDSN(t.Context(), preview, linked, "dev"); err != nil || dsn != preview {
		t.Errorf("resolveEnvDSN with --dsn = %q, %v; an explicit --dsn reconciles as before", dsn, err)
	}

	if after := stackPortState(t, linked); after != before {
		t.Fatalf("resolving the DSN claimed a port block:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// Preview ports still guard an ambient DSN when no workload declares a DSN,
// including when config.k supplies a matching fallback declaration.
func TestAmbientDSNRefusesPreviewWithoutRenderedDatabaseURL(t *testing.T) {
	if testing.Short() {
		t.Skip("git worktree and native KCL evaluation; runs in task test")
	}
	resetDevStackGlobals(t)
	_, linked := portblockRepo(t)
	mainK := strings.Replace(localStackDSNMainK,
		`env = {DATABASE_URL = "postgres://postgres:postgres@localhost:${_pg}/portblock?sslmode=disable"}`,
		`env = {API_URL = "http://localhost:${_pg}"}`, 1)
	writePortblockProject(t, linked, "dev", mainK)
	rememberKCLContext(linked, "dev", kclRenderContext{})
	before := stackPortState(t, linked)
	preview := "postgres://postgres:postgres@localhost:21040/portblock?sslmode=disable"
	t.Setenv("DATABASE_URL", preview)

	for _, fallback := range []bool{false, true} {
		if fallback {
			config := fmt.Sprintf("database_url = %q\n", preview)
			if err := os.WriteFile(filepath.Join(linked, "deploy", "kcl", "dev", "config.k"), []byte(config), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		var notStarted *stackNotStartedError
		if _, err := resolveEnvDSN(t.Context(), "", linked, "dev"); !errors.As(err, &notStarted) {
			t.Fatalf("resolveEnvDSN with ambient preview (fallback=%v) = %v; want stack-not-started refusal", fallback, err)
		}
		if _, err := resolveSeedWriteDSN(t.Context(), "", linked, "dev", false); !errors.As(err, &notStarted) {
			t.Fatalf("resolveSeedWriteDSN with ambient preview (fallback=%v) = %v; want stack-not-started refusal", fallback, err)
		}
	}
	if dsn, err := resolveEnvDSN(t.Context(), preview, linked, "dev"); err != nil || dsn != preview {
		t.Fatalf("explicit --dsn = %q, %v; want the reconciled fallback", dsn, err)
	}
	if after := stackPortState(t, linked); after != before {
		t.Fatalf("resolving the DSN wrote port registries:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// The primary checkout IS the stack a base port belongs to: it resolves the
// base port exactly as before, with no refusal.
func TestDeclaredEnvDSNPrimaryCheckoutResolvesBasePort(t *testing.T) {
	if testing.Short() {
		t.Skip("git worktree and native KCL evaluation; runs in task test")
	}
	resetDevStackGlobals(t)
	primary, _ := portblockRepo(t)
	writePortblockProject(t, primary, "dev", localStackDSNMainK)
	rememberKCLContext(primary, "dev", kclRenderContext{})
	before := stackPortState(t, primary)

	want := "postgres://postgres:postgres@localhost:21040/portblock?sslmode=disable"
	if got, err := declaredEnvStackDSN(t.Context(), primary, "dev"); err != nil || got != want {
		t.Fatalf("declaredEnvStackDSN = %q, %v; want %q and no error", got, err, want)
	}
	if got, err := resolveEnvDSN(t.Context(), "", primary, "dev"); err != nil || got != want {
		t.Fatalf("resolveEnvDSN = %q, %v; want %q", got, err, want)
	}
	if after := stackPortState(t, primary); after != before {
		t.Fatalf("resolving the DSN wrote the port registries:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// localStackFixedDSNMainK keys only its API port on the worktree; its
// database is a fixed server every checkout shares.
const localStackFixedDSNMainK = `import forge
import forge.workloads as fw
import kcl_plugin.forge as fp

_key = option("worktree") or ""
_api = fp.allocate_port(21050, _key)

output = forge.render(forge.Bundle {
    project = "portblock"
    cluster_target = forge.ClusterTarget {cluster = "k3d-portblock", namespace = "portblock-dev"}
    workloads = [fw.Workload {
        name = "api"
        image = "reg.example.com/portblock"
        env = {
            DATABASE_URL = "postgres://postgres:postgres@localhost:5432/portblock?sslmode=disable"
            API_URL = "http://localhost:${_api}"
        }
        runtime = forge.OnCluster {target = forge.ClusterTarget {cluster = "k3d-portblock", namespace = "portblock-dev"}}
    }]
})
`

// A DSN no preview produced is not refused, even in an unstarted linked
// worktree: its database is not the worktree's stack's.
func TestDeclaredEnvDSNFixedPortIgnoresUnstartedWorktree(t *testing.T) {
	if testing.Short() {
		t.Skip("git worktree and native KCL evaluation; runs in task test")
	}
	resetDevStackGlobals(t)
	_, linked := portblockRepo(t)
	writePortblockProject(t, linked, "dev", localStackFixedDSNMainK)
	rememberKCLContext(linked, "dev", kclRenderContext{})

	want := "postgres://postgres:postgres@localhost:5432/portblock?sslmode=disable"
	if got, err := declaredEnvStackDSN(t.Context(), linked, "dev"); err != nil || got != want {
		t.Fatalf("declaredEnvStackDSN = %q, %v; want %q and no error", got, err, want)
	}
}

// `forge db reset dev` with no --dsn in an unstarted linked worktree refuses
// before it connects anywhere: the refusal comes from resolving the target,
// which precedes the DROP.
func TestDBResetRefusesUnstartedWorktree(t *testing.T) {
	if testing.Short() {
		t.Skip("git worktree and native KCL evaluation; runs in task test")
	}
	resetDevStackGlobals(t)
	_, linked := portblockRepo(t)
	writePortblockProject(t, linked, "dev", localStackDSNMainK)
	// The dev gate reads the MODE as text when config.k cannot be evaluated
	// as a typed instance; a private var keeps the env's render unchanged.
	if err := os.WriteFile(filepath.Join(linked, "deploy", "kcl", "dev", "config.k"),
		[]byte("_app_config = {\n    environment = \"development\"\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rememberKCLContext(linked, "dev", kclRenderContext{})
	before := stackPortState(t, linked)

	err := runDBReset(t.Context(), resetOptions{env: "dev", yes: true, projectDir: linked})
	var notStarted *stackNotStartedError
	if !errors.As(err, &notStarted) {
		t.Fatalf("runDBReset = %v; want the stack-not-started refusal before any DROP", err)
	}
	if after := stackPortState(t, linked); after != before {
		t.Fatalf("db reset claimed a port block:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}
