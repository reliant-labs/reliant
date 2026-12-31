package cli

// The command-scoped KCL evaluation cache (kcl_eval_cache.go): an identical
// read-only evaluation runs one child per command, and anything that could
// change its answer or the machine runs a child every time.

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeKCLChildren replaces the `forge kcl eval` child with a shell that
// prints its -D options, and counts the children started. fail makes every
// child exit 1.
func fakeKCLChildren(t *testing.T, fail *atomic.Bool) *atomic.Int64 {
	t.Helper()
	prev := newKCLEvalProcess
	t.Cleanup(func() { newKCLEvalProcess = prev })
	var started atomic.Int64
	newKCLEvalProcess = func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		started.Add(1)
		var opts []string
		for i, a := range args {
			if a == "-D" && i+1 < len(args) {
				opts = append(opts, args[i+1])
			}
		}
		code := "0"
		if fail != nil && fail.Load() {
			code = "1"
		}
		// The options go through stdin, not the command line: on Windows
		// Git's sh splits an argument holding quotes (image_tag="v2")
		// differently from how os/exec joined it.
		cmd := exec.CommandContext(ctx, "sh", "-c", `cat; exit "$1"`, "sh", code)
		cmd.Stdin = strings.NewReader(strings.Join(opts, ","))
		return cmd
	}
	return &started
}

func kclCacheProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for rel, body := range map[string]string{
		"forge.yaml":             "name: cached\n",
		"deploy/kcl/prod/main.k": "output = {}\n",
		"deploy/kcl/lib/lib.k":   "x = 1\n",
	} {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func evalProd(ctx context.Context, dir string, options ...string) (string, error) {
	out, err := evalKCLSubprocess(ctx, dir, filepath.Join(dir, "deploy", "kcl", "prod"), "prod", options)
	return string(out), err
}

func TestKCLEvalCache_IdenticalReadRendersRunOneChild(t *testing.T) {
	resetDevStackGlobals(t)
	started := fakeKCLChildren(t, nil)
	dir := kclCacheProject(t)
	ctx := withKCLEvalCache(t.Context())

	first, err := evalProd(ctx, dir, "env=prod")
	if err != nil {
		t.Fatal(err)
	}
	again, err := evalProd(ctx, dir, "env=prod")
	if err != nil {
		t.Fatal(err)
	}
	if first != "env=prod" || again != first {
		t.Fatalf("cached output = %q, first = %q; want both env=prod", again, first)
	}
	if n := started.Load(); n != 1 {
		t.Fatalf("two identical renders started %d children, want 1", n)
	}

	// Another -D option is another evaluation.
	if out, err := evalProd(ctx, dir, "env=prod", `image_tag="v2"`); err != nil || out != `env=prod,image_tag="v2"` {
		t.Fatalf("render with another option = %q, %v", out, err)
	}
	if n := started.Load(); n != 2 {
		t.Fatalf("a render with another option started %d children in total, want 2", n)
	}
}

func TestKCLEvalCache_ConcurrentCallersShareOneChild(t *testing.T) {
	resetDevStackGlobals(t)
	started := fakeKCLChildren(t, nil)
	dir := kclCacheProject(t)
	ctx := withKCLEvalCache(t.Context())
	var wg sync.WaitGroup
	outs := make([]string, 6)
	for i := range outs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			outs[i], _ = evalProd(ctx, dir, "env=prod")
		}(i)
	}
	wg.Wait()
	for _, out := range outs {
		if out != "env=prod" {
			t.Fatalf("a concurrent caller got %q", out)
		}
	}
	if n := started.Load(); n != 1 {
		t.Fatalf("6 concurrent identical renders started %d children, want 1", n)
	}
}

// A file the declaration reads changing mid-command (a generate rewriting a
// .k file) is a new evaluation, not the cached one.
func TestKCLEvalCache_ChangedInputRendersAgain(t *testing.T) {
	resetDevStackGlobals(t)
	started := fakeKCLChildren(t, nil)
	dir := kclCacheProject(t)
	ctx := withKCLEvalCache(t.Context())
	if _, err := evalProd(ctx, dir, "env=prod"); err != nil {
		t.Fatal(err)
	}
	lib := filepath.Join(dir, "deploy", "kcl", "lib", "lib.k")
	if err := os.WriteFile(lib, []byte("x = 22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The size changed; move the clock too, as a rewrite does.
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(lib, later, later); err != nil {
		t.Fatal(err)
	}
	if _, err := evalProd(ctx, dir, "env=prod"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "forge.yaml"), []byte("name: renamed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := evalProd(ctx, dir, "env=prod"); err != nil {
		t.Fatal(err)
	}
	if n := started.Load(); n != 3 {
		t.Fatalf("renders around two input edits started %d children, want 3", n)
	}
}

// Unrestricted file builtins cannot be covered by the local KCL fingerprint.
// Include aliases and computed paths: eligibility must not depend on spelling
// a literal file.read call or on whether its input happens to be under deploy/.
func TestKCLEvalCache_FileDependenciesBypassCache(t *testing.T) {
	for _, declaration := range []string{
		`import file
output = file.read("internal/generated/config.yaml")`,
		`import file as inputs
path = "internal/generated/" + "config.yaml"
output = inputs.read(path)`,
		`import file as inputs
output = inputs.glob("internal/generated/*.yaml")`,
		`import file as inputs
output = inputs.exists("internal/generated/config.yaml")`,
		`import yaml as inputs
output = inputs.decode_file("internal/generated/config.yaml")`,
		`import json as inputs
output = inputs.decode_file("internal/generated/config.yaml")`,
		`import crypto
output = crypto.filesha256("internal/generated/config.yaml")`,
		`import crypto as c
output = c.filesha512("internal/generated/config.yaml")`,
		`import crypto as c
hash = c.fileblake3
output = hash("internal/generated/config.yaml")`,
		`import crypto as c
id = c.uuid
output = id()`,
	} {
		t.Run(declaration, func(t *testing.T) {
			resetDevStackGlobals(t)
			started := fakeKCLChildren(t, nil)
			dir := kclCacheProject(t)
			if err := os.WriteFile(filepath.Join(dir, "deploy/kcl/prod/main.k"), []byte(declaration), 0o644); err != nil {
				t.Fatal(err)
			}
			input := filepath.Join(dir, "internal/generated/config.yaml")
			if err := os.MkdirAll(filepath.Dir(input), 0o755); err != nil {
				t.Fatal(err)
			}
			ctx := withKCLEvalCache(t.Context())
			for _, contents := range []string{"old", "new"} {
				if err := os.WriteFile(input, []byte(contents), 0o644); err != nil {
					t.Fatal(err)
				}
				if _, err := evalProd(ctx, dir); err != nil {
					t.Fatal(err)
				}
			}
			if n := started.Load(); n != 2 {
				t.Fatalf("renders around an external input edit started %d children, want 2", n)
			}
		})
	}
}

// A dev env that asks for a free port does not end the sharing for the others.
func TestKCLEvalCache_ResolvePortInAnotherEnvKeepsSharing(t *testing.T) {
	resetDevStackGlobals(t)
	started := fakeKCLChildren(t, nil)
	dir := kclCacheProject(t)
	writeKCLFiles(t, dir, map[string]string{"deploy/kcl/dev/main.k": "import kcl_plugin.forge as fp\nport = fp.resolve_port(\"web\", 3000)\n"})
	ctx := withKCLEvalCache(t.Context())
	for range 2 {
		if _, err := evalProd(ctx, dir); err != nil {
			t.Fatal(err)
		}
	}
	if n := started.Load(); n != 1 {
		t.Fatalf("two identical renders started %d children, want 1", n)
	}
}

func TestKCLEvalCache_SymlinkTargetsBypassCache(t *testing.T) {
	for _, directory := range []bool{false, true} {
		t.Run(map[bool]string{false: "file", true: "directory"}[directory], func(t *testing.T) {
			resetDevStackGlobals(t)
			started := fakeKCLChildren(t, nil)
			dir := kclCacheProject(t)
			targetDir := t.TempDir()
			target := filepath.Join(targetDir, "lib.k")
			if err := os.WriteFile(target, []byte("x = 1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			linkTarget := target
			if directory {
				linkTarget = targetDir
			}
			if err := os.Symlink(linkTarget, filepath.Join(dir, "deploy/kcl/linked")); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			ctx := withKCLEvalCache(t.Context())
			if _, err := evalProd(ctx, dir); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, []byte("x = 2\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := evalProd(ctx, dir); err != nil {
				t.Fatal(err)
			}
			if n := started.Load(); n != 2 {
				t.Fatalf("renders around a symlink target edit started %d children, want 2", n)
			}
		})
	}
}

func TestKCLEvalCache_LocalImportsOutsideDeploy(t *testing.T) {
	resetDevStackGlobals(t)
	started := fakeKCLChildren(t, nil)
	dir := kclCacheProject(t)
	lib := filepath.Join(dir, "constants.k")
	if err := os.WriteFile(lib, []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(lib)
	if err != nil {
		t.Fatal(err)
	}
	ctx := withKCLEvalCache(t.Context())
	for range 2 {
		if _, err := evalProd(ctx, dir); err != nil {
			t.Fatal(err)
		}
	}
	if n := started.Load(); n != 1 {
		t.Fatalf("unchanged local inputs started %d children, want 1", n)
	}
	if err := os.WriteFile(lib, []byte("x = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(lib, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, err := evalProd(ctx, dir); err != nil {
		t.Fatal(err)
	}
	if n := started.Load(); n != 2 {
		t.Fatalf("same-size, same-mtime KCL edit started %d children, want 2", n)
	}
}

func TestKCLEvalCache_ExternalModulesBypassCache(t *testing.T) {
	for _, table := range []string{"dependencies", "forge_projects"} {
		t.Run(table, func(t *testing.T) {
			resetDevStackGlobals(t)
			started := fakeKCLChildren(t, nil)
			dir := kclCacheProject(t)
			mod := "[" + table + "]\nexternal = { path = \"../external\" }\n"
			if err := os.WriteFile(filepath.Join(dir, "deploy/kcl/kcl.mod"), []byte(mod), 0o644); err != nil {
				t.Fatal(err)
			}
			ctx := withKCLEvalCache(t.Context())
			for range 2 {
				if _, err := evalProd(ctx, dir); err != nil {
					t.Fatal(err)
				}
			}
			if n := started.Load(); n != 2 {
				t.Fatalf("untracked external module started %d children, want 2", n)
			}
		})
	}
}

// A render that may claim port blocks or write files runs every time: its
// side effects are the point.
func TestKCLEvalCache_ClaimingAndMaterializingRendersAreNeverCached(t *testing.T) {
	for _, c := range []kclRenderContext{
		{Blocks: "claim", Active: true},
		{Blocks: "claim", Active: true, Materialize: true},
		{Blocks: "inspect", Active: true},
	} {
		t.Run(c.Blocks+map[bool]string{true: "+materialize"}[c.Materialize], func(t *testing.T) {
			resetDevStackGlobals(t)
			started := fakeKCLChildren(t, nil)
			dir := kclCacheProject(t)
			rememberKCLContext(dir, "prod", c)
			t.Cleanup(func() { rememberKCLContext(dir, "prod", kclRenderContext{}) })
			ctx := withKCLEvalCache(t.Context())
			for range 2 {
				if _, err := evalProd(ctx, dir, "env=prod"); err != nil {
					t.Fatal(err)
				}
			}
			if n := started.Load(); n != 2 {
				t.Fatalf("two %+v renders started %d children, want 2", c, n)
			}
		})
	}
}

func TestKCLEvalCache_FailureIsNotCached(t *testing.T) {
	resetDevStackGlobals(t)
	var fail atomic.Bool
	fail.Store(true)
	started := fakeKCLChildren(t, &fail)
	dir := kclCacheProject(t)
	ctx := withKCLEvalCache(t.Context())
	if _, err := evalProd(ctx, dir, "env=prod"); err == nil {
		t.Fatal("a failing child must fail the render")
	}
	fail.Store(false)
	out, err := evalProd(ctx, dir, "env=prod")
	if err != nil || out != "env=prod" {
		t.Fatalf("the render after a failure = %q, %v; want it evaluated afresh", out, err)
	}
	if n := started.Load(); n != 2 {
		t.Fatalf("a failed render then a good one started %d children, want 2", n)
	}
}

func TestKCLEvalCache_OutsideAScopeEveryRenderRuns(t *testing.T) {
	resetDevStackGlobals(t)
	started := fakeKCLChildren(t, nil)
	dir := kclCacheProject(t)
	for range 2 {
		if _, err := evalProd(t.Context(), dir, "env=prod"); err != nil {
			t.Fatal(err)
		}
	}
	if n := started.Load(); n != 2 {
		t.Fatalf("two renders with no cache in scope started %d children, want 2", n)
	}
}

func TestKCLEvalCache_WaiterHonoursItsOwnCancellation(t *testing.T) {
	c := kclEvalCacheFrom(withKCLEvalCache(context.Background()))
	dir := kclCacheProject(t)
	release := make(chan struct{})
	running := make(chan struct{})
	go func() {
		_, _ = c.eval(context.Background(), dir, dir, []string{"a"}, func() ([]byte, error) {
			close(running)
			<-release
			return []byte("x"), nil
		})
	}()
	<-running
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.eval(ctx, dir, dir, []string{"a"}, func() ([]byte, error) {
		return nil, errors.New("a waiter must not evaluate beside the running evaluation")
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled waiter returned %v, want context.Canceled", err)
	}
	close(release)
}

// Both commands that evaluate a declaration from a dozen call sites install
// the cache for their whole run.
func TestKCLEvalCache_DeployAndEnvBuildInstallIt(t *testing.T) {
	for file, fn := range map[string]string{"deploy.go": "func dispatchDeployCmd(", "env_build.go": "func newEnvBuildCmd("} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		body := string(src)
		start := strings.Index(body, fn)
		if start < 0 {
			t.Fatalf("%s: %s not found; re-read this test's premise", file, fn)
		}
		body = body[start:]
		if end := strings.Index(body[1:], "\nfunc "); end >= 0 {
			body = body[:end+1]
		}
		if !strings.Contains(body, "withKCLEvalCache(") {
			t.Errorf("%s no longer installs the KCL evaluation cache: every render of the command runs its own child again", fn)
		}
	}
}
