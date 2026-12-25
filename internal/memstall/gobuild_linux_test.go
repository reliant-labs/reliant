// Copyright (c) 2026 Reliant Labs
//go:build linux

package memstall

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/cgroupmem"
	"github.com/reliant-labs/reliant/internal/proctree"
)

// buildLimit is a memory.high a build of the standard library's bigger
// packages, eight compiles at once, cannot get through at.
const buildLimit = 160 << 20

// startBuild starts that build, with an empty build cache, as one of the
// daemon's commands in a cgroup limited to buildLimit.
func startBuild(t *testing.T) (*proctree.Tree, *bytes.Buffer, <-chan error) {
	t.Helper()
	limiter := proctree.New(proctree.Config{CgroupRoot: delegatedCgroup(t)})
	cmd := exec.Command("go", "build", "-p", "8", "net/http", "go/types", "image/png", "encoding/xml", "html/template", "text/tabwriter")
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "GOCACHE="+t.TempDir(), "GOCACHEPROG=", "GOFLAGS=", "GO111MODULE=off", "GOMAXPROCS=8", "CGO_ENABLED=0")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	tree := limiter.Prepare(cmd, proctree.Owner{ChatID: "chat", Command: "go build"})
	if tree.Cgroup() == "" {
		tree.Started(0)
		t.Skip("the test's cgroup gives commands none of their own")
	}
	high := filepath.Join(tree.Cgroup(), "memory.high")
	if err := os.WriteFile(high, []byte(strconv.Itoa(buildLimit)), 0); err != nil {
		tree.Started(0)
		t.Skip("the test's cgroup cannot limit memory: ", err)
	}
	if err := cmd.Start(); err != nil {
		tree.Started(0)
		t.Fatal(err)
	}
	tree.Started(cmd.Process.Pid)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		tree.Kill()
		testkit.Eventually(t, "the build's processes to end", func() bool { return !tree.Populated() }, testkit.Within(10*time.Second))
		tree.Release()
	})
	return tree, &out, done
}

// A real Go build that hangs at its memory limit runs to its end once the
// watcher raised the limit, and where the limit may not be raised it is
// stopped, its output saying why.
func TestARealBuildStuckAtItsLimit(t *testing.T) {
	testkit.Slow(t, "builds a part of the standard library, more than once over its memory limit")
	plenty := func() (uint64, uint64, bool) { return 64 * gib, 48 * gib, true }
	watch := func(t *testing.T, cfg Config) {
		cfg.Interval, cfg.Window, cfg.Memory = time.Second, 10*time.Second, plenty
		ctx, stop := context.WithCancel(context.Background())
		t.Cleanup(stop)
		go New(cfg).Run(ctx)
	}

	t.Run("raised", func(t *testing.T) {
		tree, out, done := startBuild(t)
		watch(t, Config{MaxRaise: 12})
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("the build failed: %v\n%s%s", err, out, tree.LimitNote())
			}
		case <-time.After(5 * time.Minute):
			t.Fatal("the build is still stuck")
		}
		if high, _ := readUint(filepath.Join(tree.Cgroup(), "memory.high")); high <= buildLimit {
			t.Fatalf("the build ended with memory.high at %d, never raised: the test's limit is not tight enough", high)
		}
	})

	t.Run("stopped", func(t *testing.T) {
		tree, out, done := startBuild(t)
		watch(t, Config{MaxRaise: 1})
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("the build got through: the test's limit is not tight enough")
			}
		case <-time.After(5 * time.Minute):
			t.Fatal("the build was not stopped")
		}
		note := tree.LimitNote()
		if !tree.Stopped() || !strings.Contains(note, "stuck at its memory limit of 160.0 MiB") || !strings.Contains(note, "compile") {
			t.Fatalf("stopped %v, note %q, output:\n%s", tree.Stopped(), note, out)
		}
	})
}

// delegatedCgroup is a cgroup of the test's own beside the one it runs in,
// which can limit the memory of those in it. It skips where that is not
// delegated to this user.
func delegatedCgroup(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("/proc/self/cgroup")
	_, own, ok := strings.Cut(strings.TrimSpace(string(data)), "0::")
	if err != nil || !ok || filepath.Dir(own) == "/" {
		t.Skip("not on cgroup v2, or the test's cgroup has no delegated parent")
	}
	parent := filepath.Join(cgroupmem.DefaultRoot, filepath.Dir(own))
	root := filepath.Join(parent, "memstall-test-"+strconv.Itoa(os.Getpid())+"-"+filepath.Base(t.Name()))
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Skip("the parent of the test's cgroup is not delegated to this user: ", err)
	}
	t.Cleanup(func() { removeCgroups(t, root) })
	for _, dir := range []string{parent, root} {
		if err := os.WriteFile(filepath.Join(dir, "cgroup.subtree_control"), []byte("+memory +pids"), 0); err != nil {
			t.Skip("the test's cgroup cannot limit memory: ", err)
		}
	}
	return root
}

// removeCgroups removes cgroup dir and the cgroups under it, deepest first.
func removeCgroups(t *testing.T, dir string) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() {
			removeCgroups(t, filepath.Join(dir, e.Name()))
		}
	}
	if err := os.Remove(dir); err != nil && !os.IsNotExist(err) {
		t.Errorf("removing the test's cgroup: %v", err)
	}
}
