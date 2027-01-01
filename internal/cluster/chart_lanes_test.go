package cluster

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// laneFixture is two fake clusters, "hub" and "daemon", behind one kubectl
// that logs every call and stops an apply where the test says so.
type laneFixture struct {
	t   *testing.T
	dir string
	out string // the deploy's output
}

// newLaneFixture installs the fake. The clusters' kube-system namespaces carry
// hubUID and daemonUID. gate is shell run before each real apply, with $ns the
// chart's namespace; await FILE and await_line TEXT block there until a file
// exists or the deploy has printed a line.
func newLaneFixture(t *testing.T, hubUID, daemonUID, gate string) *laneFixture {
	t.Helper()
	testkit.Slow(t, "runs a fake kubectl process per call")
	cl := newFakeCluster(t)
	dir := t.TempDir()
	f := &laneFixture{t: t, dir: dir, out: filepath.Join(dir, "out")}
	for kctx, uid := range map[string]string{"hub": hubUID, "daemon": daemonUID} {
		md := map[string]any{"name": "kube-system"}
		if uid != "" {
			md["uid"] = uid
		}
		saveFakeState(cl.path+"."+kctx, fakeClusterState{Objects: []map[string]any{{"apiVersion": "v1", "kind": "Namespace", "metadata": md}}})
	}
	script := `#!/bin/sh
until_true() {
  n=0
  until "$@"; do
    n=$((n + 1))
    if [ $n -gt 1500 ]; then echo "gave up waiting for: $*" >&2; exit 1; fi
    sleep 0.02
  done
}
await() { until_true test -e "$LANES/$1"; }
await_line() { until_true grep -qF "$1" "$LANES/out"; }
case " $* " in
*" get namespace"*|*" get Namespace"*) echo "$2" >> "$LANES/uid-reads" ;;
*" --dry-run"*) ;;
*" apply "*)
  ns=""; prev=""
  for a; do [ "$prev" = -n ] && ns=$a; prev=$a; done
  echo "$2 $ns" >> "$LANES/applies"
  ` + gate + `
  ;;
esac
exec "` + filepath.Join(filepath.Dir(cl.path), "kubectl") + `" "$@"
`
	if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LANES", dir)
	t.Setenv("FORGE_FAKE_CONTEXTS", "1")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return f
}

// laneCharts builds one chart per "context/name", each owning one ConfigMap in
// a namespace of its own name.
func laneCharts(targets ...string) []renderedChart {
	var charts []renderedChart
	for _, target := range targets {
		kctx, name, _ := strings.Cut(target, "/")
		spec := HelmChartSpec{Name: name, Namespace: name, Owner: chartOwnerFixture, Prune: true}
		if kctx != "hub" {
			spec.Cluster = kctx
		}
		charts = append(charts, renderedChart{spec: spec, manifests: stampAppLabel(fmt.Sprintf(
			"apiVersion: v1\nkind: Namespace\nmetadata:\n  name: %[1]s\n---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: %[1]s-config\n  namespace: %[1]s", name), name, spec.Owner)})
	}
	return charts
}

// apply applies charts per cluster and returns what the deploy printed.
func (f *laneFixture) apply(charts []renderedChart) (string, error) {
	f.t.Helper()
	return f.applyWith(applyRenderedChartsPerCluster, charts)
}

func (f *laneFixture) applyWith(apply func(context.Context, string, []renderedChart, bool) error, charts []renderedChart) (string, error) {
	f.t.Helper()
	out, err := os.Create(f.out)
	if err != nil {
		f.t.Fatal(err)
	}
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = out, out
	applyErr := apply(context.Background(), "hub", charts, false)
	os.Stdout, os.Stderr = stdout, stderr
	if err := out.Close(); err != nil {
		f.t.Fatal(err)
	}
	printed, err := os.ReadFile(f.out)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(printed), applyErr
}

// applied lists the charts of one context, or of all with "", in the order
// their first apply was sent.
func (f *laneFixture) applied(kctx string) []string {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, "applies"))
	if err != nil {
		f.t.Fatal(err)
	}
	var names []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		at, name, _ := strings.Cut(line, " ")
		if name != "" && (kctx == "" || at == kctx) && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// leftovers says whether a chart's lock and inventory exist on its cluster.
func (f *laneFixture) leftovers(rc renderedChart) (lock, inventory bool) {
	cl := &fakeCluster{t: f.t, path: os.Getenv(fakeClusterEnv) + "." + chartContext("hub", rc.spec)}
	return cl.has("ConfigMap", chartStateNamespace, chartLockName(rc.spec)),
		cl.has("ConfigMap", chartStateNamespace, chartInventoryName(rc.spec.Name, rc.spec.Owner))
}

// sectionOrder is the charts in the order their sections start in printed, and
// fails when a chart's object is reported outside its own section.
func sectionOrder(t *testing.T, printed string) []string {
	t.Helper()
	var order []string
	for _, line := range strings.Split(printed, "\n") {
		if rest, ok := strings.CutPrefix(line, `Applying platform dependency "`); ok {
			name, _, _ := strings.Cut(rest, `"`)
			order = append(order, name)
		}
		if name, ok := strings.CutSuffix(line, "-config serverside-applied"); ok {
			name = strings.TrimPrefix(name, "configmap/")
			if len(order) == 0 || order[len(order)-1] != name {
				t.Errorf("%s's object is printed in another chart's section:\n%s", name, printed)
			}
		}
	}
	return order
}

// The first chart of each cluster waits for the other's, which only charts
// applied at the same time can satisfy. Within a cluster the declared order
// holds, and so does the output's over all of them.
func TestApplyRenderedCharts_ClustersAtTheSameTime(t *testing.T) {
	f := newLaneFixture(t, "uid-hub", "uid-daemon", `
  case $ns in
  a1) : > "$LANES/a1"; await b1 ;;
  b1) : > "$LANES/b1"; await a1 ;;
  esac`)
	charts := laneCharts("hub/a1", "daemon/b1", "hub/a2", "daemon/b2", "hub/a3")
	printed, err := f.apply(charts)
	if err != nil {
		t.Fatalf("applyRenderedChartsPerCluster: %v\n%s", err, printed)
	}
	if got, want := f.applied("hub"), []string{"a1", "a2", "a3"}; !slices.Equal(got, want) {
		t.Errorf("hub applied %v, want %v", got, want)
	}
	if got, want := f.applied("daemon"), []string{"b1", "b2"}; !slices.Equal(got, want) {
		t.Errorf("daemon applied %v, want %v", got, want)
	}
	if b, err := os.ReadFile(filepath.Join(f.dir, "uid-reads")); err != nil || strings.Count(string(b), "\n") != 2 {
		t.Errorf("read which cluster is which with %q (%v), want one read of each", b, err)
	}
	if got, want := sectionOrder(t, printed), []string{"a1", "b1", "a2", "b2", "a3"}; !slices.Equal(got, want) {
		t.Errorf("sections %v, want %v:\n%s", got, want, printed)
	}
	for _, line := range []string{`helm_chart_order = "per_cluster": applying platform dependencies to 2 clusters at the same time`, "  hub: a1, a2, a3", "  daemon: b1, b2", "Platform dependencies on daemon: applied in "} {
		if !strings.Contains(printed, line) {
			t.Errorf("the output lacks %q:\n%s", line, printed)
		}
	}
	for _, rc := range charts {
		if lock, inventory := f.leftovers(rc); lock || !inventory {
			t.Errorf("%s: lock left = %v, inventory = %v; want no lock and an inventory", rc.spec.Name, lock, inventory)
		}
	}
}

// Two contexts for one cluster, or a cluster that does not say which one it
// is: every chart goes one after another in the declared order.
func TestApplyRenderedCharts_OneLaneUnlessTheClustersDiffer(t *testing.T) {
	for name, tc := range map[string]struct{ hub, daemon, says string }{
		"one cluster under two contexts": {hub: "uid", daemon: "uid", says: "one after another, because they all go to one cluster"},
		"a cluster without a UID":        {hub: "uid", says: `one after another, because forge cannot tell which cluster "daemon" is`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newLaneFixture(t, tc.hub, tc.daemon, "")
			printed, err := f.apply(laneCharts("hub/a1", "daemon/b1", "hub/a2"))
			if err != nil {
				t.Fatalf("applyRenderedCharts: %v\n%s", err, printed)
			}
			if got, want := f.applied(""), []string{"a1", "b1", "a2"}; !slices.Equal(got, want) {
				t.Errorf("applied %v, want %v", got, want)
			}
			if strings.Contains(printed, "at the same time") || !strings.Contains(printed, tc.says) {
				t.Errorf("output should say %q and nothing of lanes:\n%s", tc.says, printed)
			}
		})
	}
}

// Without helm_chart_order an env's charts go one after another across
// clusters: b1 needs what a1 installs, so it starts only once a1 is done. The
// deploy says nothing of an order and does not ask which cluster is which.
func TestApplyRenderedCharts_DeclaredOrderAcrossClusters(t *testing.T) {
	f := newLaneFixture(t, "uid-hub", "uid-daemon", `
  case $ns in
  b1) grep -q "^configmap/a1-config serverside-applied" "$LANES/out" || { echo "error: a1 is not installed yet" >&2; exit 1; } ;;
  esac`)
	printed, err := f.applyWith(applyRenderedCharts, laneCharts("hub/a1", "daemon/b1", "hub/a2", "daemon/b2"))
	if err != nil {
		t.Fatalf("applyRenderedCharts: %v\n%s", err, printed)
	}
	if got, want := f.applied(""), []string{"a1", "b1", "a2", "b2"}; !slices.Equal(got, want) {
		t.Errorf("applied %v, want %v", got, want)
	}
	if strings.Contains(printed, "helm_chart_order") || strings.Contains(printed, "at the same time") {
		t.Errorf("the output speaks of an order the env did not declare:\n%s", printed)
	}
	if b, err := os.ReadFile(filepath.Join(f.dir, "uid-reads")); !os.IsNotExist(err) {
		t.Errorf("the clusters were asked who they are: %q (%v)", b, err)
	}
}

// a2 fails while b1 is being applied. b1 finishes, with its inventory written
// and its lock released; nothing else starts; a2 keeps its lock; and the error
// names all of them. b1 goes on only after its first line is printed, which
// happens once a2 has ended.
func TestApplyRenderedCharts_FailureInOneClusterStopsNewCharts(t *testing.T) {
	f := newLaneFixture(t, "uid-hub", "uid-daemon", `
  case $ns in
  a2) await b1; echo "error: a2 is refused" >&2; exit 1 ;;
  b1) : > "$LANES/b1"; await_line 'Applying platform dependency "b1"' ;;
  esac`)
	charts := laneCharts("hub/a1", "hub/a2", "daemon/b1", "daemon/b2", "hub/a3")
	printed, err := f.apply(charts)
	if err == nil {
		t.Fatalf("the apply succeeded:\n%s", printed)
	}
	for _, want := range []string{
		`failed: "a2" on "hub"; applied: "a1" on "hub", "b1" on "daemon"; not started: "b2" on "daemon", "a3" on "hub"`,
		"chart lock retained: kube-system/" + chartLockName(charts[1].spec),
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q:\n%v", want, err)
		}
	}
	if !strings.Contains(printed, "error: a2 is refused") {
		t.Errorf("kubectl's error is not in the output:\n%s", printed)
	}
	for i, want := range []struct{ lock, inventory bool }{{false, true}, {true, false}, {false, true}, {}, {}} {
		if lock, inventory := f.leftovers(charts[i]); lock != want.lock || inventory != want.inventory {
			t.Errorf("%s: lock = %v, inventory = %v; want %+v", charts[i].spec.Name, lock, inventory, want)
		}
	}
	if got := f.applied(""); slices.Contains(got, "b2") || slices.Contains(got, "a3") {
		t.Errorf("a chart started after the failure: %v", got)
	}
}

// b1 fails while a1 is still being applied. The deploy says so at once: a1 goes
// on only after that line is printed. b1's own output keeps its place.
func TestApplyRenderedCharts_FailureIsAnnouncedBeforeItsTurn(t *testing.T) {
	const line = `"b1" on "daemon" failed; its output follows below`
	f := newLaneFixture(t, "uid-hub", "uid-daemon", `
  case $ns in
  a1) : > "$LANES/a1"; await_line '`+line+`' ;;
  b1) await a1; echo "error: b1 is refused" >&2; exit 1 ;;
  esac`)
	printed, err := f.apply(laneCharts("hub/a1", "daemon/b1"))
	if err == nil {
		t.Fatalf("the apply succeeded:\n%s", printed)
	}
	if n := strings.Count(printed, line); n != 1 {
		t.Errorf("the failure is announced %d times, want once:\n%s", n, printed)
	}
	said, own := strings.Index(printed, line), strings.Index(printed, "error: b1 is refused")
	if a1 := strings.Index(printed, "configmap/a1-config serverside-applied"); said < 0 || a1 < said || own < a1 {
		t.Errorf("want the announcement, then a1's lines, then b1's:\n%s", printed)
	}
}

// "Nothing was applied" is only true of the whole when one chart started.
func TestChartLanesError_NothingAppliedOnlyForASingleChart(t *testing.T) {
	charts := laneCharts("hub/a1", "daemon/b1")
	refused := chartRun{started: true, err: fmt.Errorf("a1: %w", ErrNothingApplied)}
	if err := chartLanesError("hub", charts, []chartRun{refused, {}}); !errors.Is(err, ErrNothingApplied) {
		t.Errorf("only a1 started and it was refused: %v", err)
	}
	if err := chartLanesError("hub", charts, []chartRun{refused, {started: true}}); errors.Is(err, ErrNothingApplied) || !strings.Contains(err.Error(), "a1: nothing was applied") {
		t.Errorf("b1 was applied: %v", err)
	}
}

// Held lines keep their order across stdout and stderr.
func TestOutputSections(t *testing.T) {
	var got strings.Builder
	s := newOutputSections(3)
	w := func(i int) sectionWriter { return sectionWriter{s, i, &got} }
	write := func(i int, text string) { fmt.Fprintln(w(i), text) }
	write(2, "c1")
	write(1, "b1")
	write(0, "a1")
	s.end(1)
	write(2, "c2")
	write(0, "a2")
	s.end(0)
	write(2, "c3")
	s.end(2)
	if want := "a1\na2\nb1\nc1\nc2\nc3\n"; got.String() != want {
		t.Errorf("printed %q, want %q", got.String(), want)
	}
}
