package cigate

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testJudge = "forge@912a7b2c850ea203cc7827d69ed004a59827aa31 go=go1.27.4"

// machine opens one clone's verdict cache as `forge ci gate` would, with
// its own cache dir and a local forge identity naming its own executable.
func machine(t *testing.T, root, exe string, publish bool) *VerdictCache {
	t.Helper()
	v, why := openCache(t, root, t.TempDir(), "forge v1 exe=1@"+exe)
	if v == nil {
		t.Fatalf("cache off: %s", why)
	}
	if _, why := v.Share(context.Background(), SharedInput{Judge: testJudge, ForgeArgv: []string{exe}, Remote: "origin", Publish: publish, Host: filepath.Base(exe)}); why != "" {
		t.Fatalf("sharing off: %s", why)
	}
	return v
}

// The shared key carries nothing machine-local: two checkouts at different
// paths, run by forge executables at different paths, agree on it, while
// their local keys differ. A check's own command still keys it.
func TestVerdictCache_SharedKeyIsPortable(t *testing.T) {
	if testing.Short() {
		t.Skip("drives real git repositories and `go env`; runs in task test")
	}
	_, clones := sharedRemote(t, 2, map[string]string{"a.txt": "a"})
	a := machine(t, clones[0], "/opt/a/forge", false)
	b := machine(t, clones[1], "/home/b/bin/forge", false)
	on := func(root, exe string) Check {
		c := check("verify-generated", exe, "ci", "verify-generated")
		c.Env = []string{"OUT=" + filepath.Join(root, "tmp")}
		return c
	}
	ca, cb := on(clones[0], "/opt/a/forge"), on(clones[1], "/home/b/bin/forge")
	if a.Key(ca) == b.Key(cb) {
		t.Fatal("the local keys of two machines agree: the test proves nothing")
	}
	if ka, kb := a.SharedKey(ca), b.SharedKey(cb); ka == "" || ka != kb {
		t.Fatalf("shared keys differ across machines: %q vs %q", ka, kb)
	}
	if a.SharedKey(ca) == a.SharedKey(check("verify-generated", "/opt/a/forge", "ci", "verify-generated", "--strict")) {
		t.Error("a different command shares the key")
	}
}

// A forge with no portable identity (a dirty or revision-less build) does
// not share, and says why; the local cache stays on.
func TestVerdictCache_DirtyBuildRefusesSharing(t *testing.T) {
	if testing.Short() {
		t.Skip("drives real git repositories and `go env`; runs in task test")
	}
	_, clones := sharedRemote(t, 1, map[string]string{"a.txt": "a"})
	v, _ := openCache(t, clones[0], t.TempDir(), "forge dev")
	why := "this forge was built from a modified working tree, so no revision names its source"
	if _, got := v.Share(context.Background(), SharedInput{JudgeWhy: why, Remote: "origin"}); got != why {
		t.Fatalf("Share with no judge = %q", got)
	}
	if _, _, on := v.Shared(); on {
		t.Error("sharing is on without a judge")
	}
}

// A PASS published by one machine answers the same check on another
// machine's gate: the row is a shared PASS that names the host, the command
// does not run, and the --json row says where it came from.
func TestVerdictCache_SharedGateRowReuse(t *testing.T) {
	if testing.Short() {
		t.Skip("drives real git repositories and `go env`; runs in task test")
	}
	_, clones := sharedRemote(t, 2, map[string]string{"a.txt": "a"})
	ctx := context.Background()

	pub := machine(t, clones[0], "/ci/main-gate/forge", true)
	lint := check("lint", "golangci-lint", "run")
	pub.Record(lint)
	if n, why := pub.Flush(ctx); n != 1 || why != "" {
		t.Fatalf("Flush = %d, %q", n, why)
	}
	if n, why := pub.Publish(ctx); n != 1 || why != "" {
		t.Fatalf("Publish = %d, %q", n, why)
	}

	reader := machine(t, clones[1], "/home/dev/forge", false)
	r := newRecorder()
	var out bytes.Buffer
	rep := runChecks(t, []Check{lint, check("build", "go", "build")}, Options{Exec: r.run, Verdicts: reader, Out: &out, Env: []string{"PATH=" + os.Getenv("PATH")}})
	if _, ran := r.start["golangci-lint"]; ran {
		t.Error("a check another machine passed on this tree ran again")
	}
	if _, ran := r.start["go"]; !ran {
		t.Error("a check nobody passed did not run")
	}
	if !strings.Contains(out.String(), "PASS (shared ") || !strings.Contains(out.String(), "@forge") {
		t.Errorf("console:\n%s", out.String())
	}
	doc := NewDocument(rep, DocumentInput{Ran: true})
	if row := doc.Checks[0]; row.Status != StatusPass || !row.Cached || row.CachedFrom != CachedFromShared || row.CachedHost != "forge" {
		t.Errorf("--json row = %+v", row)
	}
	// The reader does not publish, so its own PASS stays on its machine.
	if n, _ := reader.Publish(ctx); n != 0 {
		t.Errorf("a reader published %d verdict(s)", n)
	}
}
