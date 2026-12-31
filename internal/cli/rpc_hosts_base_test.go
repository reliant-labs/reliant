package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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
	hosts, err := rpcHostsAt(t.Context(), dir, baseSHA, "dev")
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
	if _, err := rpcHostsAt(t.Context(), dir, "not-a-commit", "dev"); err == nil {
		t.Fatal("missing base inventory must fail")
	}
}

func TestObsRemovedRPCsInventoryUnavailable(t *testing.T) {
	old := removedRPCsHostsAtFn
	removedRPCsHostsAtFn = func(context.Context, string, string, string) ([]obsbackend.RPCHost, error) {
		return nil, errors.New("base declaration cannot be rendered")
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
