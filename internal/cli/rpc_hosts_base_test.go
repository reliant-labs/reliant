package cli

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/exitcode"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// Removing the workload declaration does not stop its deployed server. Render
// the committed base (including its imports), not the proposed environment.
func TestObsRemovedRPCsRemovedWorkload(t *testing.T) {
	testkit.Slow(t, "execs git")
	dir, git := brGitRepo(t)
	decl := filepath.Join(dir, "env.json")
	base := `{"output":{"workloads":[{"name":"legacy","kind":"service","runtime":{"type":"host","runner":"process"},"spec":{"kind":"service","image":"docker.io/operations/api:v1"}},{"name":"api","kind":"service","runtime":{"type":"host","runner":"process"},"spec":{"kind":"service","image":"reg/api:v1"}}]}}`
	if err := os.WriteFile(decl, []byte(base), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "env.json")
	git("commit", "-qm", "declare both servers")
	baseSHA := git("rev-parse", "HEAD")
	proto := filepath.Join(dir, "proto/todo/v1/todo.proto")
	if err := os.WriteFile(proto, []byte(strings.Replace(brFixture["proto/todo/v1/todo.proto"], "rpc CreateTodo", "rpc AddTodo", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(decl, []byte(`{"output":{"workloads":[]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	old := renderKCLRawHook
	renderKCLRawHook = func(_ context.Context, snapshot, _ string, _ ...string) ([]byte, error) {
		return os.ReadFile(filepath.Join(snapshot, "env.json"))
	}
	t.Cleanup(func() { renderKCLRawHook = old })
	hosts, _, err := rpcHostsAt(t.Context(), dir, baseSHA, "dev")
	if err != nil || len(hosts) != 2 || hosts[0].Service != "legacy" {
		t.Fatalf("base hosts: %+v, %v", hosts, err)
	}
	// The API still reports, but the deleted legacy server is silent.
	deps := rrFacts(func(f *obsbackend.Facts) {
		f.RPCHosts = []obsbackend.RPCHost{{Service: "api"}}
	}, rrTelemetry(nil, 14*24*time.Hour))
	out, err := rrRun(t, nil, deps, "dev", "--json", "-C", dir, "--base", baseSHA)
	doc := decode(t, out)
	if exitcode.Of(err) != 2 || doc["reason_code"] != rrReasonServerUnknown || !strings.Contains(out, "legacy") {
		t.Fatalf("silent removed workload must prevent a pass: %v\n%s", err, out)
	}
	if _, _, err := rpcHostsAt(t.Context(), dir, "not-a-commit", "dev"); err == nil {
		t.Fatal("missing base inventory must fail")
	}
}

func TestObsRemovedRPCsInventoryUnavailable(t *testing.T) {
	old := removedRPCsHostsAtFn
	removedRPCsHostsAtFn = func(context.Context, string, string, string) ([]obsbackend.RPCHost, []string, error) {
		return nil, nil, errors.New("base declaration cannot be rendered")
	}
	t.Cleanup(func() { removedRPCsHostsAtFn = old })
	for _, calls := range []string{"0", "1"} {
		o := &obsRemovedRPCsOpts{dir: t.TempDir()}
		doc := removedRPCsDoc(rrDiff(), "main", "working tree")
		deps := brLocal(rrTelemetry(map[string]string{rrDelete: calls}, 14*24*time.Hour))
		n := obsbackend.Narrow{Range: obsbackend.Range{From: obsNow.Add(-14 * 24 * time.Hour), To: obsNow}}
		if _, err := doc.readCalls(t.Context(), deps, o, "dev", n); err != nil {
			t.Fatal(err)
		}
		want := rrVerdictCannotTell
		if calls == "1" {
			want = rrCalled
		}
		if doc.Removed[0].Verdict != want {
			raw, _ := json.Marshal(doc)
			t.Fatalf("want %s: %s", want, raw)
		}
	}
}

// A workload declared as raw YAML and removed in the same change as the rpc is
// still in the base's inventory, and links the declaration never reads do not
// keep the base from being read.
func TestRPCHostsAtRawManifestsAndLinks(t *testing.T) {
	testkit.Slow(t, "execs git")
	if runtime.GOOS == "windows" {
		t.Skip("creating symbolic links needs a privilege on Windows")
	}
	dir, git := brGitRepo(t)
	base := `{"output":{"workloads":[{"name":"api","kind":"service","image":"reg/api","build":{"type":"go","cmd":"./cmd/api"},"runtime":{"type":"build-only"},"spec":{"kind":"service"}}],
		"manifests":[{"kind":"Deployment","metadata":{"name":"admin"},"spec":{"template":{"spec":{"containers":[{"image":"reg/api@sha256:1"}]}}}},
		{"kind":"StatefulSet","metadata":{"name":"nats"},"spec":{"template":{"spec":{"containers":[{"image":"nats:2"}]}}}}]}}`
	if err := os.WriteFile(filepath.Join(dir, "env.json"), []byte(base), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "examples"), 0o755); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{"examples/presets": "../internal/billing", "examples/service.go": "../internal/billing/service.go", "env.link": "env.json"} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	git("add", "env.json", "env.link", "examples")
	git("commit", "-qm", "raw manifests and links")
	baseSHA := git("rev-parse", "HEAD")
	// What the working tree holds now must not be read.
	if err := os.WriteFile(filepath.Join(dir, "env.json"), []byte(`{"output":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	old := renderKCLRawHook
	renderKCLRawHook = func(_ context.Context, snapshot, _ string, _ ...string) ([]byte, error) {
		return os.ReadFile(filepath.Join(snapshot, "env.link"))
	}
	t.Cleanup(func() { renderKCLRawHook = old })
	hosts, unread, err := rpcHostsAt(t.Context(), dir, baseSHA, "dev")
	if err != nil || len(hosts) != 1 || hosts[0].Service != "admin" || hosts[0].Object != "Deployment/admin" || strings.Join(unread, " ") != "StatefulSet/nats" {
		t.Fatalf("hosts %+v, unread %v, err %v", hosts, unread, err)
	}

	if err := os.Symlink(filepath.Join("..", filepath.Base(dir), "env.json"), filepath.Join(dir, "examples", "back")); err != nil {
		t.Fatal(err)
	}
	git("add", "examples/back")
	git("commit", "-qm", "a link that dangles")
	if _, _, err := rpcHostsAt(t.Context(), dir, git("rev-parse", "HEAD"), "dev"); err == nil || !strings.Contains(err.Error(), "examples/back") {
		t.Errorf("err = %v, want one naming the link", err)
	}
}

// Every link of the base commit must end inside its tree: the render follows
// links without knowing where the tree ends.
func TestCopyRPCHostTreeLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symbolic links needs a privilege on Windows")
	}
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		links map[string]string
		ok    bool
	}{
		"a file":                              {map[string]string{"a/link": "../kcl/main.k"}, true},
		"a directory":                         {map[string]string{"link": "kcl"}, true},
		"a link to a link":                    {map[string]string{"one": "two", "two": "kcl/main.k"}, true},
		"through a linked directory":          {map[string]string{"dir": "kcl", "link": "dir/main.k"}, true},
		"a dangling link":                     {map[string]string{"link": "gone"}, false},
		"a loop":                              {map[string]string{"one": "two", "two": "one"}, false},
		"a link to itself":                    {map[string]string{"link": "link"}, false},
		"an absolute link":                    {map[string]string{"link": outside}, false},
		"above the tree":                      {map[string]string{"link": "../../etc"}, false},
		"out of the tree and back":            {map[string]string{"link": "../tree/kcl/main.k"}, false},
		"above it through a linked directory": {map[string]string{"deep/dir": "../kcl", "link": "deep/dir/../../kcl/main.k"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			tw := tar.NewWriter(&buf)
			// Links first: the order of the archive must not matter.
			for link, target := range tc.links {
				if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: link, Linkname: target}); err != nil {
					t.Fatal(err)
				}
			}
			if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "kcl/main.k", Size: 1, Mode: 0o644}); err != nil {
				t.Fatal(err)
			}
			if _, err := tw.Write([]byte("x")); err != nil {
				t.Fatal(err)
			}
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(t.TempDir(), "tree")
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			if err := copyRPCHostTree(root, tar.NewReader(&buf)); (err == nil) != tc.ok {
				t.Errorf("err = %v, want ok %v", err, tc.ok)
			}
		})
	}
}
