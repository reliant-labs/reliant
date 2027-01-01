package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/exitcode"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/opindex"
	"github.com/reliant-labs/forge/pkg/testkit"
)

const (
	rrDelete = "todo.v1.TodoService/DeleteTodo"
	rrOld    = "todo.v1.TodoService/OldTodo"
)

func rrOp(name string) opindex.Op {
	svc, method, _ := strings.Cut(name, "/")
	return opindex.Op{Name: name, Kind: opindex.KindRPC, Package: "internal/handlers/todo", RPCService: svc, RPCMethod: method, ProtoFile: "proto/todo/v1/todo.proto", ProtoLine: 9,
		File: "internal/handlers/todo/rpc.go", Line: 3}
}

// rrDiff is a synthetic diff that removes DeleteTodo and leaves OldTodo
// deprecated.
func rrDiff() opindex.RPCDiff {
	return opindex.RPCDiff{Base: "baseb4sebaseb4se", Removed: []opindex.RemovedRPC{{Op: rrOp(rrDelete), Change: opindex.ChangeRPCRemoved}},
		Deprecated: []opindex.Op{rrOp(rrOld)}}
}

func rrUnix(t time.Time) any { return jn(fmt.Sprint(t.Unix())) }

// rrTelemetry answers the three statements: calls per procedure (0 is a
// series that did not grow, "?" one whose calls are unsettled), the api's metrics for the last covered, and the
// callers.
func rrTelemetry(calls map[string]string, covered time.Duration, callers ...[]any) *scriptedRunner {
	var rows [][]any
	for _, name := range []string{rrDelete, rrOld} {
		if n, ok := calls[name]; ok {
			last := rrUnix(obsNow.Add(-26 * time.Hour))
			if n == "0" {
				last = jn("0")
			}
			unsettled := jn("0")
			if n == "?" {
				n, last, unsettled = "0", jn("0"), jn("1")
			}
			rows = append(rows, []any{"api", "/" + name, jn(n), last, unsettled})
		}
	}
	return &scriptedRunner{answers: []scriptedAnswer{
		{"splitByChar", obsbackend.Result{Rows: rows}},
		{"uniqExact", obsbackend.Result{Rows: [][]any{
			{"api", jn(fmt.Sprint(covered.Hours())), jn("9"), rrUnix(obsNow.Add(-covered)), rrUnix(obsNow)},
		}}},
		{"otel_traces", obsbackend.Result{Rows: callers}},
	}}
}

// rrRun runs `forge obs removed-rpcs` through the real root command against a
// synthetic diff (nil: the real one) and the given backend.
func rrRun(t *testing.T, diff func() (opindex.RPCDiff, error), deps obsDeps, args ...string) (string, error) {
	t.Helper()
	if diff != nil {
		oldHosts := removedRPCsHostsAtFn
		removedRPCsHostsAtFn = func(context.Context, string, string, string) ([]obsbackend.RPCHost, []string, error) {
			return nil, nil, nil
		}
		t.Cleanup(func() { removedRPCsHostsAtFn = oldHosts })
		old := removedRPCsDiffFn
		t.Cleanup(func() { removedRPCsDiffFn = old })
		removedRPCsDiffFn = func(context.Context, string, string, string) (opindex.RPCDiff, string, error) {
			d, err := diff()
			return d, "origin/main", err
		}
	}
	old := obsDepsOverride
	t.Cleanup(func() { obsDepsOverride = old })
	deps.Now = func() time.Time { return obsNow }
	obsDepsOverride = &deps
	var out, errb strings.Builder
	cmd := newTestRootCmd(t)
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(append([]string{"obs", "removed-rpcs"}, args...))
	err := cmd.ExecuteContext(context.Background())
	return out.String(), err
}

func rrFacts(f func(*obsbackend.Facts), r obsbackend.Runner) obsDeps {
	deps := brLocal(r)
	facts := devFacts()
	f(&facts)
	deps.Facts = func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return facts, nil }
	return deps
}

// Every way the verdict comes out, with its exit status. The document's
// exit_code is the process's in each.
func TestObsRemovedRPCsVerdicts(t *testing.T) {
	const full = 14 * 24 * time.Hour
	none := map[string]string{rrDelete: "0", rrOld: "0"}
	diff := func() (opindex.RPCDiff, error) { return rrDiff(), nil }
	diffOf := func(d opindex.RPCDiff) func() (opindex.RPCDiff, error) {
		return func() (opindex.RPCDiff, error) { return d, nil }
	}
	renamed := opindex.RPCDiff{Removed: []opindex.RemovedRPC{{Op: rrOp(rrDelete), Change: opindex.ChangeRPCRenamed, RenamedTo: "todo.v1.TodoService/RemoveTodo"}}}
	unavailable := obsDeps{Facts: func(context.Context, io.Writer, string) (obsbackend.Facts, error) {
		return obsbackend.Facts{}, obsbackend.Undetermined("cannot read env")
	}}
	gap := rrTelemetry(none, full)
	gap.answers[1].res.Rows[0][1] = jn("200") // from the window's start, 136 hours missing
	quietSibling := rrTelemetry(none, full)
	quietSibling.answers[1].res.Rows = append(quietSibling.answers[1].res.Rows,
		[]any{"worker", jn("3"), jn("0"), rrUnix(obsNow.Add(-full)), rrUnix(obsNow)}) // serves no rpc
	noMetrics := &scriptedRunner{}
	nobodyCalledTheService := rrTelemetry(nil, full)
	hosts := func(hs ...obsbackend.RPCHost) func(*obsbackend.Facts) {
		return func(f *obsbackend.Facts) { f.RPCHosts = hs }
	}
	api, reporting := obsbackend.RPCHost{Service: "api", Main: "cmd/api"}, obsbackend.RPCHost{Service: "reporting", Main: "cmd/reporting"}
	// beside adds reporting's metrics for the last covered to tel.
	beside := func(tel *scriptedRunner, covered time.Duration, samples string) *scriptedRunner {
		tel.answers[1].res.Rows = append(tel.answers[1].res.Rows,
			[]any{"reporting", jn(fmt.Sprint(covered.Hours())), jn(samples), rrUnix(obsNow.Add(-covered)), rrUnix(obsNow)})
		return tel
	}

	unrelated := clusterWL("legacy", "x", "ns")
	unrelated.Build, unrelated.Spec.Image = BuildConfigEntity{}, "docker.io/operations/api:v1"

	for _, c := range []struct {
		name            string
		diff            func() (opindex.RPCDiff, error)
		deps            obsDeps
		args            []string
		exit            int
		verdict, reason string
	}{
		{"still called", diff, brLocal(rrTelemetry(map[string]string{rrDelete: "1"}, full)), nil, 1, "fail", "still_called"},
		// One call is enough, however short the history.
		{"still called, window not covered", diff, brLocal(rrTelemetry(map[string]string{rrDelete: "1"}, 48*time.Hour)), nil, 1, "fail", "still_called"},
		{"no calls", diff, brLocal(rrTelemetry(none, full)), nil, 0, "pass", "no_calls"},
		{"no calls, a service without rpcs has gaps", diff, brLocal(quietSibling), nil, 0, "pass", "no_calls"},
		{"no calls to the whole service", diff, brLocal(nobodyCalledTheService), nil, 0, "pass", "no_calls"},
		{"no calls to the service, an uninstrumented workload", diff,
			rrFacts(func(f *obsbackend.Facts) { f.RPCHosts = []obsbackend.RPCHost{{Service: "api"}, {Service: "legacy"}} }, nobodyCalledTheService), nil, 2, "cannot_tell", "server_unknown"},
		{"no calls to the service, silent workloads that cannot serve it", diff,
			rrFacts(func(f *obsbackend.Facts) {
				f.RPCHosts = []obsbackend.RPCHost{{Service: "api"}, {Service: "registry", Repo: "github.com/other/registry"}, {Service: "console", Foreign: true}}
			}, nobodyCalledTheService), nil, 0, "pass", "no_calls"},
		// The api serves the proto service and covers the window; another
		// binary that could serve it says nothing.
		{"a silent server beside a known one", diff, rrFacts(hosts(api, reporting), rrTelemetry(none, full)), nil, 2, "cannot_tell", "server_unknown"},
		{"a silent project server published under an unrelated image name", diff,
			rrFacts(hosts(api, rpcHostsOf(&KCLEntities{Workloads: []WorkloadEntity{unrelated}})[0]), rrTelemetry(none, full)), []string{"-C", rrHostsProject(t)}, 2, "cannot_tell", "server_unknown"},
		{"a silent server, nobody called the service", diff, rrFacts(hosts(api, reporting), nobodyCalledTheService), nil, 2, "cannot_tell", "server_unknown"},
		{"a second server that covers it, never called", diff, rrFacts(hosts(api, reporting), beside(rrTelemetry(none, full), full, "0")), nil, 0, "pass", "no_calls"},
		{"a second server heard of for two days", diff, rrFacts(hosts(api, reporting), beside(rrTelemetry(none, full), 48*time.Hour, "3")), nil, 2, "cannot_tell", "window_not_covered"},
		{"only another repository's server records calls", diff, rrFacts(hosts(obsbackend.RPCHost{Service: "api", Repo: "github.com/other/thing"}, reporting),
			beside(rrTelemetry(nil, full), full, "0")), nil, 2, "cannot_tell", "no_rpc_metrics"},
		{"a counter that may have grown before the window", diff, brLocal(rrTelemetry(map[string]string{rrDelete: "?"}, full)), nil, 2, "cannot_tell", "calls_unsettled"},
		{"unsettled, and one call since", diff, brLocal(rrTelemetry(map[string]string{rrDelete: "1", rrOld: "?"}, full)), nil, 1, "fail", "still_called"},
		{"window not covered", diff, brLocal(rrTelemetry(none, 5*24*time.Hour)), nil, 2, "cannot_tell", "window_not_covered"},
		{"a gap in the window", diff, brLocal(gap), nil, 2, "cannot_tell", "window_not_covered"},
		{"a shorter window that is covered", diff, brLocal(rrTelemetry(none, 5*24*time.Hour)), []string{"--since", "5d"}, 0, "pass", "no_calls"},
		{"no rpc metrics", diff, brLocal(noMetrics), nil, 2, "cannot_tell", "no_rpc_metrics"},
		{"telemetry unavailable", diff, unavailable, nil, 2, "cannot_tell", "backend_unavailable"},
		{"telemetry off", diff, rrFacts(func(f *obsbackend.Facts) { *f = obsbackend.Facts{Env: "dev", Declared: true} }, nil), nil, 2, "cannot_tell", "backend_unavailable"},
		{"the query fails", diff, brLocal(&scriptedRunner{err: errors.New("boom")}), nil, 2, "cannot_tell", "query_failed"},
		{"a rename, still called", diffOf(renamed), brLocal(rrTelemetry(map[string]string{rrDelete: "7"}, full)), nil, 1, "fail", "still_called"},
		{"nothing removed", diffOf(opindex.RPCDiff{}), unavailable, nil, 0, "pass", "nothing_removed"},
		{"nothing removed, a deprecated rpc, telemetry unavailable", diffOf(opindex.RPCDiff{Deprecated: []opindex.Op{rrOp(rrOld)}}), unavailable, nil, 0, "pass", "nothing_removed"},
		{"override a fail", diff, brLocal(rrTelemetry(map[string]string{rrDelete: "1"}, full)), []string{"--override-removed-rpcs", " INC-7 "}, 0, "overridden", "still_called"},
		{"override a cannot tell", diff, unavailable, []string{"--override-removed-rpcs", "INC-7"}, 0, "overridden", "backend_unavailable"},
		{"an override with nothing to override", diff, brLocal(rrTelemetry(none, full)), []string{"--override-removed-rpcs", "INC-7"}, 0, "pass", "no_calls"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, err := rrRun(t, c.diff, c.deps, append([]string{"dev", "--json"}, c.args...)...)
			doc := decode(t, out)
			process := exitcode.Of(err)
			if process != c.exit || doc["exit_code"] != float64(process) || doc["ok"] != (process == 0) {
				t.Errorf("exit %d, document %v ok %v, want %d (%v)", process, doc["exit_code"], doc["ok"], c.exit, err)
			}
			if doc["verdict"] != c.verdict || doc["reason_code"] != c.reason || doc["schema"] != schemaObsRemovedRPCs {
				t.Errorf("verdict %v reason_code %v, want %s %s\n%s", doc["verdict"], doc["reason_code"], c.verdict, c.reason, out)
			}
			ov, overridden := doc["override"].(map[string]any)
			if overridden != (c.verdict == "overridden") || (overridden && ov["reason"] != "INC-7") {
				t.Errorf("override = %v", doc["override"])
			}
			// An unknown count is absent, never 0.
			for _, r := range doc["removed"].([]any) {
				rpc := r.(map[string]any)
				if _, counted := rpc["calls"]; counted == (rpc["verdict"] == "cannot_tell") {
					t.Errorf("%v: calls %v with verdict %v", rpc["name"], rpc["calls"], rpc["verdict"])
				}
			}
			text, terr := rrRun(t, c.diff, c.deps, append([]string{"dev"}, c.args...)...)
			if exitcode.Of(terr) != c.exit || !strings.Contains(text, "dev: "+strings.ToUpper(strings.ReplaceAll(c.verdict, "_", " "))) || !strings.Contains(text, "Not checked:") {
				t.Errorf("text, exit %d:\n%s", exitcode.Of(terr), text)
			}
		})
	}
}

func TestObsRemovedRPCsWrongRequests(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		diff error
		want int
	}{
		{"an override without its reason", []string{"dev", "--override-removed-rpcs", " "}, nil, 1},
		{"a window longer than metrics are kept", []string{"dev", "--since", "31d"}, nil, 1},
		{"a window that is not positive", []string{"dev", "--since", "0s"}, nil, 1},
		{"--backend is not a backend", []string{"dev", "--backend", "nope"}, nil, 1},
		{"--fields names no field", []string{"dev", "--fields", "nope"}, nil, 1},
		{"a rev names no commit", []string{"dev"}, obsbackend.Wrong("--base names no commit"), 1},
		{"not a git checkout", []string{"dev"}, obsbackend.Undetermined("not in a git checkout"), 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			sr := &scriptedRunner{}
			out, err := rrRun(t, func() (opindex.RPCDiff, error) { return rrDiff(), c.diff }, brLocal(sr), append(c.args, "--json")...)
			doc := decode(t, out)
			if got := exitcode.Of(err); got != c.want || doc["exit_code"] != float64(got) || doc["ok"] != false || len(sr.ran) != 0 {
				t.Errorf("exit %d (%v), document %v, ran %d; want %d and no query", got, err, doc["exit_code"], len(sr.ran), c.want)
			}
		})
	}
}

// The document names who still calls: the serving service, the calling ones
// and the browser releases, and every key it carries is a --fields path.
func TestObsRemovedRPCsDocument(t *testing.T) {
	tel := rrTelemetry(map[string]string{rrDelete: "12", rrOld: "0"}, 14*24*time.Hour,
		[]any{"api", rrDelete, "server", "v7", jn("20")}, []any{"api", rrDelete, "server", "", jn("10")}, []any{"billing", rrDelete, "client", "v9", jn("10")})
	diff := func() (opindex.RPCDiff, error) {
		d := rrDiff()
		d.Warnings = []string{"base: x"}
		d.Removed[0].RenamedTo = "todo.v1.TodoService/X"
		return d, nil
	}
	out, err := rrRun(t, diff, brLocal(tel), "dev", "--json", "--override-removed-rpcs", "INC-7")
	if err != nil {
		t.Fatal(err)
	}
	var doc obsRemovedRPCsDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	r := doc.Removed[0]
	if *r.Calls != 12 || r.CallsSource != "metric" || !r.LastCall.Equal(obsNow.Add(-26*time.Hour)) ||
		fmt.Sprint(r.Callers) != "[{billing v9 10}]" || fmt.Sprint(r.Releases) != "[{v7 20}]" || len(r.Services) != 1 || r.Services[0].Service != "api" {
		t.Errorf("removed = %+v", r)
	}
	if d := doc.Deprecated[0]; d.Name != rrOld || d.Verdict != rrNotCalled || *d.Calls != 0 {
		t.Errorf("deprecated = %+v", d)
	}
	if !strings.Contains(fmt.Sprint(doc.Suggested), "forge obs traces dev --route "+rrDelete) {
		t.Errorf("suggested = %v", doc.Suggested)
	}
	if strings.Contains(out, "null") {
		t.Errorf("a list is null:\n%s", out)
	}
	var m map[string]any
	_ = json.Unmarshal([]byte(out), &m)
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				p := strings.TrimPrefix(prefix+"."+k, ".")
				if _, err := obsRemovedRPCsSchema.ParseFields(p); err != nil && !strings.Contains("schema ok exit_code error", p) {
					t.Errorf("%s: %v", p, err)
				}
				walk(p, c)
			}
		case []any:
			for _, c := range x {
				walk(prefix, c)
			}
		}
	}
	walk("", m)

	text, _ := rrRun(t, diff, brLocal(tel), "dev")
	for _, w := range []string{rrDelete, "CALLED", "12", "called by, last 7d of sampled spans: billing@v9 (~10)", "client releases, last 7d of sampled spans: v7 (~20)",
		rrOld, "ready to remove", "option deprecated = true;", "--override-removed-rpcs", "FAIL (still_called)", "the last 14d"} {
		if !strings.Contains(text, w) {
			t.Errorf("text lacks %q:\n%s", w, text)
		}
	}
}

// The reason names every silent service, in a sentence that agrees with them.
func TestObsRemovedRPCsSilentServices(t *testing.T) {
	for want, silent := range map[string][]string{
		`: legacy could serve todo.v1.TodoService, and neither metric this check looks for (rpc.server.calls and go.goroutine.count) was seen from it in the window, so a call may have gone unseen. If it runs this project's code, make sure it exports them; if it does not, pass --override-removed-rpcs "<reason>"`:             {"legacy"},
		`: legacy and old could serve todo.v1.TodoService, and neither metric this check looks for (rpc.server.calls and go.goroutine.count) was seen from them in the window, so a call may have gone unseen. If they run this project's code, make sure they export them; if they do not, pass --override-removed-rpcs "<reason>"`: {"legacy", "old"},
		": a, legacy and old could serve todo.v1.TodoService, and": {"a", "legacy", "old"},
	} {
		facts := func(f *obsbackend.Facts) {
			for _, s := range silent {
				f.RPCHosts = append(f.RPCHosts, obsbackend.RPCHost{Service: s})
			}
		}
		out, _ := rrRun(t, func() (opindex.RPCDiff, error) { return rrDiff(), nil }, rrFacts(facts, rrTelemetry(nil, 14*24*time.Hour)), "dev")
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// A silent raw object is named by its kind, and what the check leaves out is
// listed without changing the verdict.
func TestObsRemovedRPCsRawManifests(t *testing.T) {
	diff := func() (opindex.RPCDiff, error) { return rrDiff(), nil }
	raw := rrFacts(func(f *obsbackend.Facts) {
		f.RPCHosts = []obsbackend.RPCHost{{Service: "api"}, {Service: "admin", Object: "Deployment/admin"}}
	}, rrTelemetry(nil, 14*24*time.Hour))
	out, err := rrRun(t, diff, raw, "dev")
	if exitcode.Of(err) != 2 || !strings.Contains(out, "admin (Deployment/admin) could serve todo.v1.TodoService") {
		t.Errorf("exit %d:\n%s", exitcode.Of(err), out)
	}

	unread := rrFacts(func(f *obsbackend.Facts) { f.RPCUnread = []string{"Deployment/temporal", "HelmChart/redis"} }, rrTelemetry(nil, 14*24*time.Hour))
	out, err = rrRun(t, diff, unread, "dev", "--json")
	if doc := decode(t, out); err != nil || doc["verdict"] != rrVerdictPass || fmt.Sprint(doc["not_considered"]) != "[Deployment/temporal HelmChart/redis]" {
		t.Errorf("%v:\n%s", err, out)
	}
	if text, _ := rrRun(t, diff, unread, "dev"); !strings.Contains(text, "Not considered, because nothing ties them to a build of this env (raw manifests, Helm charts): Deployment/temporal, HelmChart/redis.") {
		t.Errorf("text:\n%s", text)
	}
}

// An env the control plane first deployed inside the window is judged from
// that deploy. Metrics that merely start late prove nothing: without the
// ledger's date, or when they start after it, it stays "cannot tell".
func TestObsRemovedRPCsYoungEnv(t *testing.T) {
	const day = 24 * time.Hour
	none := map[string]string{rrDelete: "0", rrOld: "0"}
	hosted := []obsbackend.RPCHost{{Service: "api", Hosted: true}, {Service: "registry", Repo: "github.com/other/registry"}}
	for _, c := range []struct {
		name     string
		hosts    []obsbackend.RPCHost
		covered  time.Duration
		deployed time.Duration // before now; 0: the ledger does not say
		err      error
		calls    map[string]string
		exit     int
		reason   string
		want     string // in the text
	}{
		{"covered since the first deploy", hosted, 5 * day, 5*day + time.Hour, nil, none, 0, "no_calls", "calls over the last 5d, since the env was first deployed (2026-10-17T11:00:00Z)"},
		{"covered since the first deploy, one call", hosted, 5 * day, 5*day + time.Hour, nil, map[string]string{rrDelete: "1"}, 1, "still_called", "FAIL (still_called)"},
		{"metrics start two days after it", hosted, 5 * day, 7 * day, nil, none, 2, "window_not_covered", "2d into the time since the env was first deployed"},
		{"the ledger does not say", hosted, 5 * day, 0, nil, none, 2, "window_not_covered", "9d into the window"},
		{"the ledger cannot be read", hosted, 5 * day, 0, errors.New("permission_denied"), none, 2, "window_not_covered", "warning: when the env was first deployed is unknown: permission_denied"},
		{"a server something else runs", []obsbackend.RPCHost{{Service: "api"}}, 5 * day, 5 * day, nil, none, 2, "window_not_covered", "9d into the window"},
		{"an hour old, no metrics yet", hosted, 0, time.Hour, nil, none, 2, "window_not_covered", "since the env was first deployed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			deps := rrFacts(func(f *obsbackend.Facts) { f.RPCHosts = c.hosts }, rrTelemetry(c.calls, c.covered))
			deps.FirstDeploy = func(_ context.Context, env string, after time.Time) (time.Time, error) {
				if env != "dev" || !after.Equal(obsNow.Add(-14*day)) {
					t.Errorf("asked for %s after %s", env, after)
				}
				if c.deployed == 0 {
					return time.Time{}, c.err
				}
				return obsNow.Add(-c.deployed), c.err
			}
			diff := func() (opindex.RPCDiff, error) { return rrDiff(), nil }
			out, err := rrRun(t, diff, deps, "dev", "--json")
			doc := decode(t, out)
			if exitcode.Of(err) != c.exit || doc["reason_code"] != c.reason {
				t.Errorf("exit %d reason_code %v, want %d %s\n%s", exitcode.Of(err), doc["reason_code"], c.exit, c.reason, out)
			}
			if text, _ := rrRun(t, diff, deps, "dev"); !strings.Contains(text, c.want) {
				t.Errorf("text lacks %q:\n%s", c.want, text)
			}
		})
	}
}

// A deprecated rpc is ready to remove by the same evidence.
func TestObsRemovedRPCsDeprecated(t *testing.T) {
	const full = 14 * 24 * time.Hour
	silent := func(f *obsbackend.Facts) { f.RPCHosts = []obsbackend.RPCHost{{Service: "api"}, {Service: "reporting"}} }
	diff := func() (opindex.RPCDiff, error) {
		return opindex.RPCDiff{Deprecated: []opindex.Op{rrOp(rrOld)}}, nil
	}
	for want, deps := range map[string]obsDeps{
		"ready to remove": brLocal(rrTelemetry(map[string]string{rrOld: "0"}, full)),
		"still called":    rrFacts(silent, rrTelemetry(map[string]string{rrOld: "1"}, full)),
		"cannot tell":     rrFacts(silent, rrTelemetry(map[string]string{rrOld: "0"}, full)),
		"cannot tell ":    brLocal(rrTelemetry(map[string]string{rrOld: "?"}, full)),
	} {
		if out, err := rrRun(t, diff, deps, "dev"); err != nil || !strings.Contains(out, strings.TrimSpace(want)) {
			t.Errorf("want %q (%v):\n%s", want, err, out)
		}
	}
}

// Spans only add calls the metric missed.
func TestObsRemovedRPCsCallOnlyInSpans(t *testing.T) {
	tel := rrTelemetry(map[string]string{rrDelete: "0"}, 14*24*time.Hour, []any{"billing", rrDelete, "client", "", jn("10")})
	out, err := rrRun(t, func() (opindex.RPCDiff, error) { return rrDiff(), nil }, brLocal(tel), "dev", "--json")
	r := decode(t, out)["removed"].([]any)[0].(map[string]any)
	if exitcode.Of(err) != 1 || r["calls_source"] != "spans" || r["calls"] != float64(10) {
		t.Errorf("exit %d removed %v", exitcode.Of(err), r)
	}
}

// A window the metrics do not cover names the longest one they do.
func TestObsRemovedRPCsSuggestsTheCoveredWindow(t *testing.T) {
	out, _ := rrRun(t, func() (opindex.RPCDiff, error) { return rrDiff(), nil },
		brLocal(rrTelemetry(map[string]string{rrDelete: "0"}, 5*24*time.Hour)), "dev", "--json", "--base", "v1")
	doc := decode(t, out)
	if s := fmt.Sprint(doc["suggested"]); !strings.Contains(s, "forge obs removed-rpcs dev --since 5d --base v1") {
		t.Errorf("suggested = %s", s)
	}
}

func TestObsRemovedRPCsGit(t *testing.T) {
	testkit.Slow(t, "execs git")
	dir, git := brGitRepo(t)
	proto := filepath.Join(dir, "proto/todo/v1/todo.proto")
	if err := os.WriteFile(proto, []byte(strings.Replace(brFixture["proto/todo/v1/todo.proto"], "rpc CreateTodo", "rpc AddTodo", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	unavailable := obsDeps{Facts: func(context.Context, io.Writer, string) (obsbackend.Facts, error) {
		return obsbackend.Facts{}, obsbackend.Undetermined("cannot read env")
	}}
	run := func(args ...string) (map[string]any, int) {
		t.Helper()
		out, err := rrRun(t, nil, unavailable, append([]string{"prod", "--json", "-C"}, args...)...)
		return decode(t, out), exitcode.Of(err)
	}
	// The uncommitted rename is the working tree's, not HEAD's.
	doc, code := run(dir)
	removed := doc["removed"].([]any)
	if code != 2 || len(removed) != 1 || removed[0].(map[string]any)["renamed_to"] != "todo.v1.TodoService/AddTodo" || doc["base"] != git("rev-parse", "main") {
		t.Errorf("exit %d doc %v", code, doc)
	}
	if doc, code = run(dir, "--head", "HEAD"); code != 0 || doc["reason_code"] != "nothing_removed" {
		t.Errorf("exit %d doc %v", code, doc)
	}
	if _, code = run(dir, "--base", "no-such-rev"); code != 1 {
		t.Errorf("a base that names no commit: exit %d", code)
	}
	plain := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(plain))
	if _, code = run(plain); code != 2 {
		t.Errorf("not a git checkout: exit %d", code)
	}
	// History that does not reach the base is a failure to look.
	git("checkout", "-q", "--orphan", "alone")
	git("commit", "-q", "-am", "alone")
	if _, code = run(dir); code != 2 {
		t.Errorf("no shared history: exit %d", code)
	}
}

// proto-breaking.yml's removed-rpcs job looks for this line in `forge obs
// --help` to tell a forge without the command, so it must stay there.
func TestObsRemovedRPCsIsListedInTheHelp(t *testing.T) {
	var out strings.Builder
	cmd := newTestRootCmd(t)
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"obs", "--help"})
	if err := cmd.Execute(); err != nil || !strings.Contains(out.String(), "\n  removed-rpcs ") {
		t.Errorf("forge obs --help lists no removed-rpcs (%v):\n%s", err, out.String())
	}
}
